package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type indexFile struct {
	Messages      map[string]string `json:"messages"`
	Conversations map[string]string `json:"conversations"`
}
type pendingFile struct {
	Path          string            `json:"path"`
	Keys          []string          `json:"keys"`
	Marker        string            `json:"marker"`
	Content       string            `json:"content"`
	Conversations map[string]string `json:"conversations"`
}
type item struct {
	key, cid, title, sender, text, raw, attachments string
	kind                                            int
	timestamp                                       int64
	conversationType                                int
	mid                                             any
	images                                          []string
}

func idHash(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:8]) }
func safeName(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, s)
	s = strings.Trim(s, " .")
	if s == "" {
		return "未命名"
	}
	r := []rune(s)
	if len(r) > 40 {
		s = string(r[:40])
	}
	return s
}
func readIndex(root string) (indexFile, error) {
	idx := indexFile{Messages: map[string]string{}, Conversations: map[string]string{}}
	b, e := os.ReadFile(filepath.Join(root, ".dingkb", "index.json"))
	if os.IsNotExist(e) {
		return idx, nil
	}
	if e != nil {
		return idx, e
	}
	if e = json.Unmarshal(b, &idx); e != nil {
		return idx, e
	}
	if idx.Messages == nil {
		idx.Messages = map[string]string{}
	}
	if idx.Conversations == nil {
		idx.Conversations = map[string]string{}
	}
	return idx, nil
}
func commitPending(root string, idx *indexFile) error {
	p := filepath.Join(root, ".dingkb", "pending.json")
	b, e := os.ReadFile(p)
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	var pending pendingFile
	if e = json.Unmarshal(b, &pending); e != nil {
		return e
	}
	target := filepath.Join(root, pending.Path)
	rel, e := filepath.Rel(root, target)
	if e != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("待恢复文件路径无效")
	}
	old, e := os.ReadFile(target)
	if e != nil && !os.IsNotExist(e) {
		return e
	}
	if !strings.Contains(string(old), pending.Marker) {
		if e = atomicWrite(target, append(old, []byte(pending.Content)...)); e != nil {
			return e
		}
	}
	for _, key := range pending.Keys {
		idx.Messages[key] = pending.Path
	}
	for cid, path := range pending.Conversations {
		idx.Conversations[cid] = path
	}
	if e = atomicJSON(filepath.Join(root, ".dingkb", "index.json"), idx); e != nil {
		return e
	}
	return os.Remove(p)
}
func readItems(s *chatStore) ([]item, error) {
	return readItemsProgress(s, nil)
}
func readItemsProgress(s *chatStore, progress func(string, int, int)) ([]item, error) {
	query := []string{}
	for _, t := range s.tables {
		query = append(query, fmt.Sprintf(`SELECT primaryKey,mid,cid,senderId,contentType,content,attachments,createdAt FROM "%s" WHERE coalesce(recallStatus,0)=0`, t))
	}
	rows, e := s.db.Query(`SELECT m.primaryKey,m.mid,m.cid,m.senderId,coalesce(m.contentType,0),coalesce(m.content,''),coalesce(m.attachments,''),coalesce(m.createdAt,0),coalesce(c.title,''),coalesce(c.type,0),coalesce(nullif(u.realName,''),nullif(u.nick,''),'') FROM (` + strings.Join(query, " UNION ALL ") + `) m LEFT JOIN tbconversation c ON c.cid=m.cid LEFT JOIN tbuser_profile_v2 u ON u.uid=m.senderId ORDER BY m.createdAt,m.primaryKey`)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []item{}
	for rows.Next() {
		var x item
		var pk any
		var sender sql.NullInt64
		if e = rows.Scan(&pk, &x.mid, &x.cid, &sender, &x.kind, &x.raw, &x.attachments, &x.timestamp, &x.title, &x.conversationType, &x.sender); e != nil {
			return nil, e
		}
		if x.cid == "" || x.timestamp <= 0 {
			return nil, fmt.Errorf("消息缺少会话或时间，无法安全导出")
		}
		x.key = x.cid + ":" + fmt.Sprint(pk)
		if x.sender == "" && sender.Valid {
			x.sender = fmt.Sprint(sender.Int64)
		}
		if x.sender == "" {
			x.sender = "未知发送人"
		}
		if x.title == "" {
			x.title = x.cid
		}
		x.text = messageText(x.kind, x.raw)
		out = append(out, x)
		if progress != nil && len(out)%256 == 0 {
			progress("扫描聊天记录", len(out), 0)
		}
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	rows.Close()
	if progress != nil {
		progress("解析图片信息", 0, len(out))
	}
	for i := range out {
		if progress != nil && i%128 == 0 {
			progress("解析图片信息", i, len(out))
		}
		if out[i].kind == 2 || strings.Contains(out[i].text, "[图片]") {
			ir, e := s.db.Query(`SELECT local_path FROM im_image_info WHERE cid=? AND mid=?`, out[i].cid, out[i].mid)
			if e != nil {
				return nil, e
			}
			for ir.Next() {
				var p sql.NullString
				if e = ir.Scan(&p); e != nil {
					ir.Close()
					return nil, e
				}
				if p.Valid && p.String != "" {
					out[i].images = append(out[i].images, p.String)
				}
			}
			e = ir.Err()
			ir.Close()
			if e != nil {
				return nil, e
			}
		}
	}
	return out, nil
}

type attachment struct{ name, path string }

func mapValue(m map[string]any, k string) string { v, _ := m[k].(string); return v }
func attachments(x item) []attachment {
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
		if name == "" && path == "" {
			continue
		}
		key := name + "\x00" + path
		if !seen[key] {
			out = append(out, attachment{name, path})
			seen[key] = true
		}
	}
	if p := mapValue(data, "blurredPath"); p != "" {
		out = append(out, attachment{filepath.Base(p), p})
	}
	for _, p := range x.images {
		out = append(out, attachment{filepath.Base(p), p})
	}
	return out
}
func copyAsset(src, dest string) error {
	if strings.HasPrefix(src, `\\`) || !filepath.IsAbs(src) {
		return fmt.Errorf("非本地路径")
	}
	in, e := os.Open(src)
	if e != nil {
		return e
	}
	defer in.Close()
	st, e := in.Stat()
	if e != nil || !st.Mode().IsRegular() {
		return fmt.Errorf("资源不可用")
	}
	out, e := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if os.IsExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	_, e = io.Copy(out, in)
	if e == nil {
		e = out.Sync()
	}
	ce := out.Close()
	if e == nil {
		e = ce
	}
	if e != nil {
		os.Remove(dest)
	}
	return e
}
func exportMessages(root string, s *chatStore) (int, error) {
	return exportMessagesContext(context.Background(), root, s)
}
func exportMessagesContext(ctx context.Context, root string, s *chatStore) (int, error) {
	return exportMessagesProgress(ctx, root, s, nil)
}
func exportMessagesProgress(ctx context.Context, root string, s *chatStore, progress func(string, int, int)) (int, error) {
	if progress != nil {
		progress("读取同步索引", 0, 0)
	}
	idx, e := readIndex(root)
	if e != nil {
		return 0, e
	}
	if e = commitPending(root, &idx); e != nil {
		return 0, e
	}
	if progress != nil {
		progress("读取并解析聊天记录", 0, 0)
	}
	items, e := readItemsProgress(s, progress)
	if e != nil {
		return 0, e
	}
	groups := map[string][]item{}
	for _, x := range items {
		if _, ok := idx.Messages[x.key]; ok {
			continue
		}
		dir := idx.Conversations[x.cid]
		if dir == "" {
			kind := "群聊"
			if x.conversationType == 1 {
				kind = "单聊"
			}
			dir = filepath.Join(kind, safeName(x.title)+"_"+idHash(x.cid))
			idx.Conversations[x.cid] = dir
		}
		day := time.UnixMilli(x.timestamp).Local().Format("2006-01-02")
		p := filepath.Join(dir, day, day+".md")
		groups[p] = append(groups[p], x)
	}
	paths := make([]string, 0, len(groups))
	for p := range groups {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	if progress != nil {
		progress("写入 Markdown", 0, len(paths))
	}
	count := 0
	for i, p := range paths {
		if e := ctx.Err(); e != nil {
			return count, e
		}
		list := groups[p]
		var content strings.Builder
		keys := []string{}
		for _, x := range list {
			keys = append(keys, x.key)
			fmt.Fprintf(&content, "\n<!-- dingkb:%s -->\n### %s %s\n\n%s\n", idHash(x.key), time.UnixMilli(x.timestamp).Local().Format("15:04:05"), strings.ReplaceAll(x.sender, "\n", " "), x.text)
			for i, a := range attachments(x) {
				name := a.name
				if name == "" {
					name = "附件"
				}
				ext := filepath.Ext(name)
				dest := safeName(strings.TrimSuffix(name, ext)) + "_" + idHash(x.key+fmt.Sprint(i)) + ext
				if e = os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0700); e != nil {
					return count, e
				}
				available := false
				if a.path != "" && filepath.IsAbs(a.path) && !strings.HasPrefix(a.path, `\\`) {
					if info, statErr := os.Stat(a.path); statErr == nil && info.Mode().IsRegular() {
						available = true
					} else if statErr != nil && !os.IsNotExist(statErr) {
						return count, statErr
					}
				}
				if available {
					if e = copyAsset(a.path, filepath.Join(root, filepath.Dir(p), dest)); e != nil {
						return count, e
					}
					link := (&url.URL{Path: dest}).EscapedPath()
					if x.kind == 2 {
						fmt.Fprintf(&content, "\n![图片](%s)\n", link)
					} else {
						fmt.Fprintf(&content, "\n[附件：%s](%s)\n", strings.ReplaceAll(name, "]", "\\]"), link)
					}
				} else {
					fmt.Fprintf(&content, "\n[附件未缓存：%s]\n", name)
				}
			}
			if x.text == "" {
				fmt.Fprintf(&content, "\n[未识别消息类型 %d]\n\n    %s\n", x.kind, strings.ReplaceAll(x.raw, "\n", "\n    "))
			}
		}
		marker := "<!-- dingkb-batch:" + idHash(strings.Join(keys, "\x00")) + " -->"
		content.WriteString("\n" + marker + "\n")
		pending := pendingFile{Path: p, Keys: keys, Marker: marker, Content: content.String(), Conversations: idx.Conversations}
		if e = atomicJSON(filepath.Join(root, ".dingkb", "pending.json"), pending); e != nil {
			return count, e
		}
		if e = commitPending(root, &idx); e != nil {
			return count, e
		}
		count += len(list)
		if progress != nil {
			progress("写入 Markdown", i+1, len(paths))
		}
	}
	return count, nil
}
