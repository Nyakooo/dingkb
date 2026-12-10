package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

type item struct {
	key, cid, title, sender, text, raw, attachments string
	senderID                                        string
	extension, reactions, atIDs, replyTo            string
	kind, creatorType                               int
	notice                                          bool
	timestamp                                       int64
	conversationType                                int
	mid                                             any
	images                                          []attachment
}

func idHash(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:8]) }
func readItems(s *chatStore) ([]item, error) {
	return readItemsProgress(s, nil)
}
func readItemsProgress(s *chatStore, progress func(string, int, int)) ([]item, error) {
	return readItemsForUser(s, "", progress)
}

// profileNameExpr 优先展示“姓名(昵称)”，只有一项时展示该项。
const profileNameExpr = `CASE WHEN coalesce(u.realName,'')<>'' AND coalesce(u.nick,'')<>'' AND u.realName<>u.nick THEN u.realName||'('||u.nick||')' ELSE coalesce(nullif(u.realName,''),nullif(u.nick,''),'') END`

func readItemsForUser(s *chatStore, uid string, progress func(string, int, int)) ([]item, error) {
	query := []string{}
	for _, t := range s.tables {
		creatorExpr := "0"
		if tableHasColumn(s.db, t, "creatorType") {
			creatorExpr = "coalesce(creatorType,0)"
		}
		atExpr := "''"
		if tableHasColumn(s.db, t, "atIds") {
			atExpr = "coalesce(atIds,'')"
		}
		query = append(query, fmt.Sprintf(`SELECT primaryKey,mid,cid,senderId,contentType,%s AS creatorType,content,attachments,extension,%s AS atIds,createdAt FROM "%s" WHERE coalesce(recallStatus,0)=0`, creatorExpr, atExpr, t))
	}
	rows, e := s.db.Query(`SELECT m.primaryKey,m.mid,m.cid,m.senderId,coalesce(m.contentType,0),coalesce(m.creatorType,0),coalesce(m.content,''),coalesce(m.attachments,''),coalesce(m.extension,''),coalesce(m.atIds,''),coalesce(m.createdAt,0),coalesce(c.title,''),coalesce(c.type,0),` + profileNameExpr + ` FROM (` + strings.Join(query, " UNION ALL ") + `) m LEFT JOIN tbconversation c ON c.cid=m.cid LEFT JOIN tbuser_profile_v2 u ON u.uid=m.senderId ORDER BY m.createdAt,m.primaryKey`)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []item{}
	for rows.Next() {
		var x item
		var pk any
		var sender sql.NullInt64
		if e = rows.Scan(&pk, &x.mid, &x.cid, &sender, &x.kind, &x.creatorType, &x.raw, &x.attachments, &x.extension, &x.atIDs, &x.timestamp, &x.title, &x.conversationType, &x.sender); e != nil {
			return nil, e
		}
		if x.cid == "" || x.timestamp <= 0 {
			return nil, fmt.Errorf("消息缺少会话或时间，无法安全导出")
		}
		x.key = x.cid + ":" + fmt.Sprint(pk)
		if x.sender == "" && sender.Valid {
			x.sender = fmt.Sprint(sender.Int64)
		}
		if sender.Valid {
			x.senderID = fmt.Sprint(sender.Int64)
		}
		if x.sender == "" {
			x.sender = "未知发送人"
		}
		if x.title == "" {
			x.title = x.cid
		}
		x.text = messageText(x.kind, x.raw, x.extension)
		if x.creatorType == 2 || systemNotice(x.extension) || selfOnlyNotice(x.text, x.senderID, uid) {
			x.notice = true
			if md := noticeMarkdown(x.attachments); md != "" {
				x.text = plainTemplateText(md)
			}
		}
		out = append(out, x)
		if progress != nil && len(out)%256 == 0 {
			progress("扫描聊天记录", len(out), 0)
		}
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	rows.Close()
	profiles := map[string]string{}
	profileRows, err := s.db.Query(`SELECT uid, ` + profileNameExpr + ` FROM tbuser_profile_v2 u`)
	if err != nil {
		return nil, err
	}
	for profileRows.Next() {
		var id, name string
		if err = profileRows.Scan(&id, &name); err != nil {
			profileRows.Close()
			return nil, err
		}
		if name != "" {
			profiles[id] = name
		}
	}
	if err = profileRows.Err(); err != nil {
		profileRows.Close()
		return nil, err
	}
	profileRows.Close()
	midToKey := make(map[string]string, len(out))
	for i := range out {
		out[i].reactions = reactionJSON(out[i].extension, profiles)
		if out[i].mid != nil {
			midToKey[out[i].cid+"\x00"+fmt.Sprint(out[i].mid)] = out[i].key
		}
	}
	for i := range out {
		if srcMid := replySourceMid(out[i].extension); srcMid != "" {
			if target := midToKey[out[i].cid+"\x00"+srcMid]; target != "" && target != out[i].key {
				out[i].replyTo = target
			}
		}
	}
	if uid != "" {
		for i := range out {
			if out[i].conversationType != 1 {
				continue
			}
			parts := strings.Split(out[i].cid, ":")
			if len(parts) != 2 {
				continue
			}
			other := ""
			if parts[0] == uid {
				other = parts[1]
			} else if parts[1] == uid {
				other = parts[0]
			}
			if name := profiles[other]; name != "" {
				out[i].title = name
			}
		}
	}
	// 新版钉钉的资料表不再写 realName，真实姓名只出现在回复/引用的元数据与 @ 列表中。
	names := displayNameMap(out)
	if len(names) > 0 {
		for i := range out {
			if name := names[out[i].senderID]; name != "" {
				out[i].sender = cleanDisplayName(name)
			}
		}
	}
	for i := range out {
		if strings.Contains(out[i].text, "@") {
			out[i].text = resolveAtMentions(out[i].text, out[i].atIDs, names, profiles)
		}
	}
	var imageTable bool
	if e := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='im_image_info')`).Scan(&imageTable); e != nil {
		return nil, e
	}
	if progress != nil {
		progress("解析图片信息", 0, len(out))
	}
	for i := range out {
		if progress != nil && i%128 == 0 {
			progress("解析图片信息", i, len(out))
		}
		if out[i].kind == 2 || strings.Contains(out[i].text, "[图片]") {
			if imageTable {
				ir, e := s.db.Query(`SELECT local_path,url FROM im_image_info WHERE cid=? AND mid=?`, out[i].cid, out[i].mid)
				if e != nil {
					return nil, e
				}
				for ir.Next() {
					var p, remote sql.NullString
					if e = ir.Scan(&p, &remote); e != nil {
						ir.Close()
						return nil, e
					}
					if p.String != "" || remote.String != "" {
						name := filepath.Base(p.String)
						if p.String == "" {
							name = "图片"
						}
						out[i].images = append(out[i].images, attachment{name: name, path: p.String, remote: remote.String})
					}
				}
				e = ir.Err()
				ir.Close()
				if e != nil {
					return nil, e
				}
			}
			if len(out[i].images) == 0 {
				var c struct {
					Filepath string `json:"filepath"`
					Filename string `json:"filename"`
					URL      string `json:"url"`
					PicURL   string `json:"picUrl"`
				}
				if json.Unmarshal([]byte(out[i].raw), &c) == nil {
					remote := strings.TrimSpace(c.URL)
					if remote == "" {
						remote = strings.TrimSpace(c.PicURL)
					}
					if _, err := allowedRemote(remote); err != nil {
						remote = ""
					}
					fp := strings.TrimSpace(c.Filepath)
					if fp != "" || remote != "" {
						name := c.Filename
						if name == "" && fp != "" {
							name = filepath.Base(fp)
						}
						if name == "" {
							name = "图片.jpg"
						}
						out[i].images = append(out[i].images, attachment{name: name, path: fp, remote: remote, image: true})
					}
				}
			}
		}
	}
	return out, nil
}

type attachment struct {
	name, path, remote string
	image              bool
}

// displayNameMap 从回复/引用消息的 sourceNick、@ 元数据的 atOpenIds 中提取 UID → 显示名。
// 新版钉钉的 tbuser_profile_v2.realName 持续为空，真实姓名只保留在这些消息元数据里。
func displayNameMap(items []item) map[string]string {
	names := map[string]string{}
	for _, x := range items {
		if x.atIDs != "" {
			var m map[string]string
			if json.Unmarshal([]byte(x.atIDs), &m) == nil {
				for uid, name := range m {
					if uid != "10" {
						betterName(names, uid, name)
					}
				}
			}
		}
		if strings.Contains(x.raw, "atOpenIds") {
			var v any
			if json.Unmarshal([]byte(x.raw), &v) == nil {
				harvestNames(v, names, 0)
			}
		}
		if !strings.Contains(x.attachments, "sourceNick") {
			continue
		}
		var ext map[string]any
		if json.Unmarshal([]byte(x.extension), &ext) != nil {
			continue
		}
		uid := stringField(ext["sourceSenderId"])
		if uid == "" {
			continue
		}
		var raw []any
		if json.Unmarshal([]byte(x.attachments), &raw) != nil {
			continue
		}
		for _, v := range raw {
			m := objectValue(v)
			if m == nil {
				continue
			}
			if e := objectValue(m["extension"]); e != nil {
				if name := stringField(e["sourceNick"]); name != "" {
					betterName(names, uid, name)
				}
			}
		}
	}
	return names
}

var atUIDPattern = regexp.MustCompile(`@(\d+)`)

// resolveAtMentions 把消息正文里的 @UID 占位符替换为可读人名。
// 优先使用消息自带的 atIds 映射，缺失时按 UID 回退到全局姓名表和资料表。
func resolveAtMentions(text, atIDs string, fallbacks ...map[string]string) string {
	if !strings.Contains(text, "@") {
		return text
	}
	local := map[string]string{}
	if atIDs != "" {
		_ = json.Unmarshal([]byte(atIDs), &local)
	}
	matches := atUIDPattern.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return text
	}
	var b strings.Builder
	last := 0
	for _, m := range matches {
		start, end := m[0], m[1]
		uid := text[m[2]:m[3]]
		// 跳过邮箱等紧跟在 ASCII 标识符后的 @数字，以及 @163.com 这类域名。
		if start > 0 {
			c := text[start-1]
			if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '%' || c == '+' || c == '-' {
				continue
			}
		}
		if end+1 < len(text) && text[end] == '.' {
			c := text[end+1]
			if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
				continue
			}
		}
		name := strings.TrimSpace(local[uid])
		if name == "" && len(uid) >= 5 {
			for _, fb := range fallbacks {
				if v := strings.TrimSpace(fb[uid]); v != "" {
					name = v
					break
				}
			}
		}
		if name == "" {
			continue
		}
		b.WriteString(text[last:start])
		b.WriteByte('@')
		b.WriteString(cleanDisplayName(name))
		last = end
	}
	if last == 0 {
		return text
	}
	b.WriteString(text[last:])
	return b.String()
}

// harvestNames 递归解析消息 JSON（含被转义的字符串），收集 atOpenIds 中的 UID → 显示名。
func harvestNames(v any, names map[string]string, depth int) {
	if depth > 8 {
		return
	}
	switch t := v.(type) {
	case map[string]any:
		if m, ok := t["atOpenIds"].(map[string]any); ok {
			for uid, nv := range m {
				if name, ok := nv.(string); ok {
					betterName(names, uid, name)
				}
			}
		}
		for _, c := range t {
			harvestNames(c, names, depth+1)
		}
	case []any:
		for _, c := range t {
			harvestNames(c, names, depth+1)
		}
	case string:
		s := strings.TrimSpace(t)
		if strings.HasPrefix(s, "{") || strings.HasPrefix(s, "[") {
			var nv any
			if json.Unmarshal([]byte(s), &nv) == nil {
				harvestNames(nv, names, depth+1)
			}
		}
	}
}

// betterName 优先保留带括号的“姓名(昵称)”形式，避免被只有昵称的记录覆盖。
func betterName(names map[string]string, uid, name string) {
	uid = strings.TrimSpace(uid)
	name = strings.TrimSpace(name)
	if uid == "" || name == "" {
		return
	}
	if old := names[uid]; old == "" || (strings.Contains(name, "(") && !strings.Contains(old, "(")) {
		names[uid] = name
	}
}

// cleanDisplayName 把“姓名(姓名)”这种重复形式收拢成单个姓名。
func cleanDisplayName(name string) string {
	name = strings.TrimSpace(name)
	if i := strings.Index(name, "("); i > 0 && strings.HasSuffix(name, ")") && name[:i] == name[i+1:len(name)-1] {
		return name[:i]
	}
	return name
}

func stringField(v any) string {
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case float64:
		return strconv.FormatInt(int64(t), 10)
	case json.Number:
		return t.String()
	}
	return ""
}

func objectValue(v any) map[string]any {
	switch t := v.(type) {
	case map[string]any:
		return t
	case string:
		var m map[string]any
		if json.Unmarshal([]byte(t), &m) == nil {
			return m
		}
	}
	return nil
}

// uidKey 把 JSON 数字 UID 转成精确的十进制字符串，避免科学计数法。
func uidKey(v any) string {
	switch x := v.(type) {
	case float64:
		return strconv.FormatInt(int64(x), 10)
	case json.Number:
		return x.String()
	default:
		return strings.TrimSpace(fmt.Sprint(v))
	}
}

func replySourceMid(extension string) string {
	if !strings.Contains(extension, "sourceMessageId") {
		return ""
	}
	var m map[string]any
	if json.Unmarshal([]byte(extension), &m) != nil {
		return ""
	}
	return stringField(m["sourceMessageId"])
}

// reactionJSON 从钉钉消息 extension 中提取表情回应摘要。
func reactionJSON(extension string, profiles map[string]string) string {
	if extension == "" {
		return ""
	}
	var outer map[string]any
	if json.Unmarshal([]byte(extension), &outer) != nil {
		return ""
	}
	body := ""
	switch v := outer["interaction"].(type) {
	case string:
		body = v
	case map[string]any:
		b, e := json.Marshal(v)
		if e != nil {
			return ""
		}
		body = string(b)
	}
	if body == "" {
		return ""
	}
	var meta struct {
		SampleEmotions []struct {
			Name  string `json:"name"`
			Count int    `json:"count"`
			Type  int    `json:"emotionTypeV2"`
			Uids  []any  `json:"uids"`
		} `json:"sampleEmotions"`
	}
	if json.Unmarshal([]byte(body), &meta) != nil {
		return ""
	}
	out := make([]storedReaction, 0, len(meta.SampleEmotions))
	for _, e := range meta.SampleEmotions {
		if e.Name == "" || e.Count <= 0 {
			continue
		}
		r := storedReaction{Name: e.Name, Count: e.Count, Type: e.Type}
		for _, u := range e.Uids {
			name := profiles[uidKey(u)]
			if name == "" {
				continue
			}
			dup := false
			for _, got := range r.Users {
				if got == name {
					dup = true
					break
				}
			}
			if !dup {
				r.Users = append(r.Users, name)
			}
		}
		out = append(out, r)
	}
	if len(out) == 0 {
		return ""
	}
	b, e := json.Marshal(out)
	if e != nil {
		return ""
	}
	return string(b)
}

var embeddedRemote = regexp.MustCompile(`!?\[([^\]]*)\]\((https://[^\s)]+)\)`)

func mapValue(m map[string]any, k string) string { v, _ := m[k].(string); return v }
func attachments(x item) []attachment {
	if x.kind == 102 {
		return nil
	}
	var data map[string]any
	_ = json.Unmarshal([]byte(x.raw), &data)
	all := []any{}
	var raw []any
	if json.Unmarshal([]byte(x.attachments), &raw) == nil {
		all = append(all, raw...)
	}
	if a, ok := data["attachments"].([]any); ok {
		all = append(all, a...)
	}
	out := []attachment{}
	seen := map[string]bool{}
	for _, v := range all {
		if str, ok := v.(string); ok {
			_ = json.Unmarshal([]byte(str), &v)
		}
		m, ok := v.(map[string]any)
		if !ok {
			continue
		}
		ext, _ := m["extension"].(map[string]any)
		if str, ok := m["extension"].(string); ok {
			_ = json.Unmarshal([]byte(str), &ext)
		}
		name := mapValue(ext, "f_name")
		if name == "" {
			name = mapValue(m, "filename")
		}
		path := mapValue(ext, "path")
		if path == "" {
			path = mapValue(m, "filepath")
		}
		if name == "" && path != "" {
			name = filepath.Base(path)
		}
		remote := mapValue(m, "url")
		if name == "" && remote != "" {
			name = "附件"
		}
		if name == "" && path == "" && remote == "" {
			continue
		}
		key := name + "\x00" + path + "\x00" + remote
		if !seen[key] {
			out = append(out, attachment{name: name, path: path, remote: remote})
			seen[key] = true
		}
	}
	if len(out) == 0 && len(x.images) == 0 {
		if p := mapValue(data, "blurredPath"); p != "" {
			out = append(out, attachment{name: filepath.Base(p), path: p, image: true})
		}
	}
	out = append(out, dedupeImageAttachments(x.images)...)
	if x.kind == 2 && len(out) > 1 {
		out = []attachment{bestImageAttachment(out)}
	}
	for _, match := range embeddedRemote.FindAllStringSubmatch(x.text, -1) {
		if _, err := allowedRemote(match[2]); err != nil {
			continue
		}
		found := false
		for _, a := range out {
			if a.remote == match[2] {
				found = true
				break
			}
		}
		if found {
			continue
		}
		name := match[1]
		if name == "" || name == "FromImage" {
			name = "图片"
		}
		out = append(out, attachment{name: name, remote: match[2], image: strings.HasPrefix(match[0], "!")})
	}
	return out
}

var dingImageResizeSuffix = regexp.MustCompile(`_[0-9]+x[0-9]+[^/?]*$`)

// imageCanonicalURL 去掉钉钉图片 URL 末尾的缩放后缀（如 _620x10000q90.webp）和查询参数，
// 以便把同一张图片的不同分辨率缓存归并为同一组。
func imageCanonicalURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	p := dingImageResizeSuffix.ReplaceAllString(u.Path, "")
	return strings.ToLower(u.Host + p)
}

// dedupeImageAttachments 按规范化 URL 合并同一张图片的多份分辨率缓存，每张图只保留最清晰的一份。
func dedupeImageAttachments(list []attachment) []attachment {
	if len(list) <= 1 {
		return list
	}
	var order []string
	groups := map[string][]attachment{}
	for i, a := range list {
		key := imageCanonicalURL(a.remote)
		if key == "" && a.path != "" {
			key = "path:" + strings.ToLower(a.path)
		}
		if key == "" {
			key = fmt.Sprintf("idx:%d", i)
		}
		if _, ok := groups[key]; !ok {
			order = append(order, key)
		}
		groups[key] = append(groups[key], a)
	}
	out := make([]attachment, 0, len(order))
	for _, key := range order {
		out = append(out, bestImageAttachment(groups[key]))
	}
	return out
}

// stripDingImageResizeSuffix 去掉钉钉图片 URL 末尾的缩放后缀（如 _200x200q90.webp）以尝试请求原图。
func stripDingImageResizeSuffix(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return raw
	}
	stripped := dingImageResizeSuffix.ReplaceAllString(u.Path, "")
	if stripped == u.Path {
		return raw
	}
	u.Path = stripped
	u.RawPath = ""
	return u.String()
}

// bestImageAttachment 从同一条图片消息的多个候选分辨率/缓存副本中挑出最清晰的一张。
// 优先选择本机存在且体积最大的文件，同时保留候选集中可用的远程下载地址。
func bestImageAttachment(list []attachment) attachment {
	best := list[0]
	bestExist, bestSize := fileStatSize(best.path)
	bestRemote := best.remote
	for _, cur := range list[1:] {
		if cur.remote != "" {
			if bestRemote == "" {
				bestRemote = cur.remote
			} else if dingImageResizeSuffix.MatchString(bestRemote) && !dingImageResizeSuffix.MatchString(cur.remote) {
				bestRemote = cur.remote
			}
		}
		curExist, curSize := fileStatSize(cur.path)
		better := false
		switch {
		case curExist && !bestExist:
			better = true
		case curExist && bestExist:
			better = curSize > bestSize
		case !curExist && !bestExist:
			better = cur.remote != "" && best.remote == ""
		}
		if better {
			best, bestExist, bestSize = cur, curExist, curSize
		}
	}
	if best.remote == "" && bestRemote != "" {
		best.remote = bestRemote
	}
	return best
}

func fileStatSize(path string) (bool, int64) {
	if path == "" || !filepath.IsAbs(path) || strings.HasPrefix(path, `\\`) {
		return false, 0
	}
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		return false, 0
	}
	return true, st.Size()
}
