package main

import (
	"context"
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
	edited                                          bool
	key, cid, title, sender, text, raw, attachments string
	midKey                                          string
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

func messageMID(v any) string {
	if v == nil {
		return ""
	}
	var s string
	switch x := v.(type) {
	case string:
		s = x
	case []byte:
		s = string(x)
	default:
		s = fmt.Sprint(x)
	}
	s = strings.TrimSpace(s)
	if s == "" || s == "0" {
		return ""
	}
	return s
}

func readItemsForUser(s *chatStore, uid string, progress func(string, int, int)) ([]item, error) {
	var out []item
	err := scanItems(context.Background(), s, uid, 0, nil, nil, nil, progress, nil, func(batch []item) error {
		out = append(out, batch...)
		return nil
	})
	return out, err
}

const scanBatchSize = 1000

func messageSource(s *chatStore) string {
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

	return "(" + strings.Join(query, " UNION ALL ") + ")"
}

func loadChatProfiles(ctx context.Context, s *chatStore) (map[string]string, error) {
	profiles := map[string]string{}
	profileRows, err := s.db.QueryContext(ctx, `SELECT uid, `+profileNameExpr+` FROM tbuser_profile_v2 u`)
	if err != nil {
		return nil, err
	}
	defer profileRows.Close()
	for profileRows.Next() {
		var id, name string
		if err = profileRows.Scan(&id, &name); err != nil {
			return nil, err
		}
		if name != "" {
			profiles[id] = name
		}
	}
	return profiles, profileRows.Err()
}

func loadChatConversations(ctx context.Context, s *chatStore, uid string, profiles map[string]string) (map[string]chatConversation, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT cid,coalesce(title,''),coalesce(type,0) FROM tbconversation WHERE cid IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]chatConversation{}
	for rows.Next() {
		var c chatConversation
		if err := rows.Scan(&c.CID, &c.Title, &c.Type); err != nil {
			return nil, err
		}
		if uid != "" && c.Type == 1 {
			if a, b, ok := strings.Cut(c.CID, ":"); ok {
				other := ""
				if a == uid {
					other = b
				} else if b == uid {
					other = a
				}
				if name := profiles[other]; name != "" {
					c.Title = name
				}
			}
		}
		out[c.CID] = c
	}
	return out, rows.Err()
}

func scanWindowClause(colPrefix string, sinceTs int64, backfillCIDs []string) (string, []any) {
	if sinceTs <= 0 {
		return "", nil
	}
	args := make([]any, 0, 1+len(backfillCIDs))
	args = append(args, sinceTs)
	if len(backfillCIDs) == 0 {
		return fmt.Sprintf(`coalesce(%screatedAt,0)>=?`, colPrefix), args
	}
	placeholders := strings.Repeat("?,", len(backfillCIDs))
	placeholders = placeholders[:len(placeholders)-1]
	for _, cid := range backfillCIDs {
		args = append(args, cid)
	}
	return fmt.Sprintf(`(coalesce(%screatedAt,0)>=? OR %scid IN (%s))`, colPrefix, colPrefix, placeholders), args
}

// consume 返回后复用批次缓冲区。sinceTs > 0 时仅增量扫描该时间之后的消息，
// 对 backfillCIDs 中的会话放开时间窗口以回补新拉取的历史消息，并结合 seedNames 补全历史人名。
func scanItems(ctx context.Context, s *chatStore, uid string, sinceTs int64, backfillCIDs []string, seedNames map[string]string, existingByMid map[string]string, progress func(string, int, int), prepare func(map[string]chatConversation, []item) error, consume func([]item) error) error {
	source := messageSource(s)
	profiles, err := loadChatProfiles(ctx, s)
	if err != nil {
		return err
	}
	conversations, err := loadChatConversations(ctx, s, uid, profiles)
	if err != nil {
		return err
	}
	// 先收集跨批次依赖，只有存在引用时才建立消息 ID 索引。
	names := map[string]string{}
	for k, v := range seedNames {
		names[k] = v
	}
	var cards []item
	replies := map[string]string{}
	metaSQL := `SELECT cid,coalesce(contentType,0),coalesce(content,''),coalesce(attachments,''),coalesce(extension,''),coalesce(atIds,'') FROM ` + source + ` WHERE (contentType=2950 OR atIds<>'' OR instr(content,'atOpenIds') OR instr(attachments,'sourceNick') OR instr(extension,'sourceMessageId'))`
	var metaArgs []any
	if clause, args := scanWindowClause("", sinceTs, backfillCIDs); clause != "" {
		metaSQL += ` AND ` + clause
		metaArgs = append(metaArgs, args...)
	}
	metaSQL += ` ORDER BY createdAt,primaryKey`
	meta, err := s.db.QueryContext(ctx, metaSQL, metaArgs...)
	if err != nil {
		return err
	}
	defer meta.Close()
	for meta.Next() {
		var x item
		if err = meta.Scan(&x.cid, &x.kind, &x.raw, &x.attachments, &x.extension, &x.atIDs); err != nil {
			return err
		}
		collectDisplayNames(names, x)
		if mid := replySourceMid(x.extension); mid != "" {
			replies[x.cid+"\x00"+mid] = ""
		}
		if x.kind == 2950 && prepare != nil {
			cards = append(cards, item{kind: x.kind, raw: x.raw})
		}
	}
	if err = meta.Err(); err != nil {
		return err
	}
	if len(replies) > 0 {
		if err := resolveReplyKeys(ctx, s, source, replies, existingByMid); err != nil {
			return err
		}
	}
	if prepare != nil {
		if err = prepare(conversations, cards); err != nil {
			return err
		}
	}
	imageInfo, e := loadImageInfoMap(ctx, s)
	if e != nil {
		return e
	}

	msgSQL := `SELECT m.primaryKey,m.mid,m.cid,m.senderId,coalesce(m.contentType,0),coalesce(m.creatorType,0),coalesce(m.content,''),coalesce(m.attachments,''),coalesce(m.extension,''),coalesce(m.atIds,''),coalesce(m.createdAt,0) FROM ` + source + ` m`
	var msgArgs []any
	if clause, args := scanWindowClause("m.", sinceTs, backfillCIDs); clause != "" {
		msgSQL += ` WHERE ` + clause
		msgArgs = append(msgArgs, args...)
	}
	msgSQL += ` ORDER BY m.createdAt,m.primaryKey`
	rows, e := s.db.QueryContext(ctx, msgSQL, msgArgs...)
	if e != nil {
		return e
	}
	defer rows.Close()
	batch := make([]item, 0, scanBatchSize)
	scanned := 0
	for rows.Next() {
		var x item
		var pk any
		var sender sql.NullInt64
		if e = rows.Scan(&pk, &x.mid, &x.cid, &sender, &x.kind, &x.creatorType, &x.raw, &x.attachments, &x.extension, &x.atIDs, &x.timestamp); e != nil {
			return e
		}
		if x.cid == "" || x.timestamp <= 0 {
			return fmt.Errorf("消息缺少会话或时间，无法安全导出")
		}
		x.midKey = messageMID(x.mid)
		if x.midKey != "" && existingByMid != nil {
			mk := x.cid + "\x00" + x.midKey
			if existing := existingByMid[mk]; existing != "" {
				x.key = existing
			} else {
				x.key = x.cid + ":" + fmt.Sprint(pk)
				existingByMid[mk] = x.key
			}
		} else {
			x.key = x.cid + ":" + fmt.Sprint(pk)
		}

		if sender.Valid {
			x.senderID = strconv.FormatInt(sender.Int64, 10)
			x.sender = profiles[x.senderID]
			if x.sender == "" {
				x.sender = x.senderID
			}
		}
		if x.sender == "" {
			x.sender = "未知发送人"
		}
		conv := conversations[x.cid]
		x.title, x.conversationType = conv.Title, conv.Type
		if x.title == "" {
			x.title = x.cid
		}
		x.text = messageText(x.kind, x.raw, x.extension)
		if x.creatorType == 2 || (x.extension != "" && systemNotice(x.extension)) || selfOnlyNotice(x.text, x.senderID, uid) {
			x.notice = true
			if md := noticeMarkdown(x.attachments); md != "" {
				x.text = plainTemplateText(md)
			}
		}

		x.reactions = reactionJSON(x.extension, profiles)
		if strings.Contains(x.extension, "editCount") || strings.Contains(x.extension, "editTime") {
			var fields map[string]any
			if json.Unmarshal([]byte(x.extension), &fields) == nil {
				count, _ := strconv.ParseInt(stringField(fields["editCount"]), 10, 64)
				when, _ := strconv.ParseInt(stringField(fields["editTime"]), 10, 64)
				x.edited = count > 0 || when > 0
			}
		}
		if mid := replySourceMid(x.extension); mid != "" {
			if target := replies[x.cid+"\x00"+mid]; target != x.key {
				x.replyTo = target
			}
		}
		if name := names[x.senderID]; name != "" {
			x.sender = cleanDisplayName(name)
		}
		if strings.Contains(x.text, "@") {
			x.text = resolveAtMentions(x.text, x.atIDs, names, profiles)
		}
		if strings.Contains(x.text, "^") {
			x.text = resolveCaretUIDs(x.text, x.atIDs, names, profiles)
		}
		if x.kind == 2 || strings.Contains(x.text, "[图片]") {
			loadItemImages(&x, imageInfo)
		}
		batch = append(batch, x)
		scanned++
		if progress != nil && scanned%256 == 0 {
			progress("扫描聊天记录", scanned, 0)
		}
		if len(batch) == scanBatchSize {
			if err := consume(batch); err != nil {
				return err
			}
			clear(batch)
			batch = batch[:0]
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(batch) > 0 {
		return consume(batch)
	}
	return nil
}

func resolveReplyKeys(ctx context.Context, s *chatStore, source string, replies map[string]string, existingByMid map[string]string) error {
	// 优先直接命中本地已记录的稳定 key，剩余再按被引用的 mid 分批回查源库。
	mids := make([]string, 0, len(replies))
	seenMid := make(map[string]struct{}, len(replies))
	for k := range replies {
		if existing := existingByMid[k]; existing != "" {
			replies[k] = existing
			continue
		}
		if i := strings.IndexByte(k, 0); i >= 0 && i+1 < len(k) {
			m := k[i+1:]
			if _, ok := seenMid[m]; !ok {
				seenMid[m] = struct{}{}
				mids = append(mids, m)
			}
		}
	}
	if len(mids) == 0 {
		return nil
	}
	const chunkSize = 200
	for start := 0; start < len(mids); start += chunkSize {
		end := start + chunkSize
		if end > len(mids) {
			end = len(mids)
		}
		part := mids[start:end]
		placeholders := make([]string, len(part))
		args := make([]any, len(part))
		for i, m := range part {
			placeholders[i] = "?"
			args[i] = m
		}
		ids, err := s.db.QueryContext(ctx, "SELECT cid,mid,primaryKey FROM "+source+" WHERE mid IN ("+strings.Join(placeholders, ",")+") ORDER BY createdAt,primaryKey", args...)
		if err != nil {
			return err
		}
		for ids.Next() {
			var cid, mid, pk string
			if err = ids.Scan(&cid, &mid, &pk); err != nil {
				ids.Close()
				return err
			}
			k := cid + "\x00" + mid
			if _, ok := replies[k]; ok {
				if existing := existingByMid[k]; existing != "" {
					replies[k] = existing
				} else {
					replies[k] = cid + ":" + pk
				}
			}
		}
		err = ids.Err()
		ids.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func loadImageInfoMap(ctx context.Context, s *chatStore) (map[string][]attachment, error) {
	var imageTable bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='im_image_info')`).Scan(&imageTable); err != nil {
		return nil, err
	}
	if !imageTable {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT cid, mid, coalesce(local_path,''), coalesce(url,'') FROM im_image_info`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]attachment{}
	for rows.Next() {
		var cid, p, remote string
		var mid any
		if err = rows.Scan(&cid, &mid, &p, &remote); err != nil {
			return nil, err
		}
		if p == "" && remote == "" {
			continue
		}
		mk := messageMID(mid)
		if mk == "" {
			continue
		}
		name := filepath.Base(p)
		if p == "" {
			name = "图片"
		}
		k := cid + "\x00" + mk
		out[k] = append(out[k], attachment{name: name, path: p, remote: remote})
	}
	return out, rows.Err()
}

func loadItemImages(x *item, imageInfo map[string][]attachment) {
	if x.kind == 102 || x.kind == 2950 {
		return
	}
	if imageInfo != nil && x.midKey != "" {
		if imgs := imageInfo[x.cid+"\x00"+x.midKey]; len(imgs) > 0 {
			x.images = append(x.images, imgs...)
		}
	}
	if len(x.images) == 0 {
		var c struct {
			Filepath string `json:"filepath"`
			Filename string `json:"filename"`
			URL      string `json:"url"`
			PicURL   string `json:"picUrl"`
		}
		if json.Unmarshal([]byte(x.raw), &c) == nil {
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
				x.images = append(x.images, attachment{name: name, path: fp, remote: remote, image: true})
			}
		}
	}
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
		collectDisplayNames(names, x)
	}
	return names
}

func collectDisplayNames(names map[string]string, x item) {
	if x.atIDs != "" && x.atIDs != "{}" {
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
	if !strings.Contains(x.attachments, "sourceNick") || !strings.Contains(x.extension, "sourceSenderId") {
		return
	}
	var ext struct {
		SourceSenderID any `json:"sourceSenderId"`
	}
	if json.Unmarshal([]byte(x.extension), &ext) != nil {
		return
	}
	uid := stringField(ext.SourceSenderID)
	if uid == "" {
		return
	}
	var raw []any
	if json.Unmarshal([]byte(x.attachments), &raw) != nil {
		return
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

var atUIDPattern = regexp.MustCompile(`@(\d+)`)
var caretUIDPattern = regexp.MustCompile(`\^(\d{5,})`)

// resolveCaretUIDs 把钉钉系统通知里的 ^UID 占位符（如 "^100001 已将^100002 添加为群管理员"）替换为可读人名。
func resolveCaretUIDs(text, atIDs string, fallbacks ...map[string]string) string {
	if !strings.Contains(text, "^") {
		return text
	}
	local := map[string]string{}
	if atIDs != "" {
		_ = json.Unmarshal([]byte(atIDs), &local)
	}
	matches := caretUIDPattern.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return text
	}
	var b strings.Builder
	last := 0
	for _, m := range matches {
		start, end := m[0], m[1]
		uid := text[m[2]:m[3]]
		if start > 0 {
			c := text[start-1]
			if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' {
				continue
			}
		}
		name := strings.TrimSpace(local[uid])
		if name == "" {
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
		b.WriteString(cleanDisplayName(name))
		last = end
	}
	if last == 0 {
		return text
	}
	b.WriteString(text[last:])
	return b.String()
}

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
	var m struct {
		SourceMessageID any `json:"sourceMessageId"`
	}
	if json.Unmarshal([]byte(extension), &m) != nil {
		return ""
	}
	return stringField(m.SourceMessageID)
}

// reactionJSON 从钉钉消息 extension 中提取表情回应摘要。
func reactionJSON(extension string, profiles map[string]string) string {
	if !strings.Contains(extension, "interaction") {
		return ""
	}
	var outer struct {
		Interaction json.RawMessage `json:"interaction"`
	}
	if json.Unmarshal([]byte(extension), &outer) != nil || len(outer.Interaction) == 0 {
		return ""
	}
	body := ""
	if outer.Interaction[0] == '"' {
		if json.Unmarshal(outer.Interaction, &body) != nil {
			return ""
		}
	} else if outer.Interaction[0] == '{' {
		body = string(outer.Interaction)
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
	if x.kind == 102 || x.kind == 2950 {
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
