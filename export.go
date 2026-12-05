package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

type item struct {
	key, cid, title, sender, text, raw, attachments string
	senderID                                        string
	kind                                            int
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
func readItemsForUser(s *chatStore, uid string, progress func(string, int, int)) ([]item, error) {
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
		if sender.Valid {
			x.senderID = fmt.Sprint(sender.Int64)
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
	if uid != "" {
		profiles := map[string]string{}
		profileRows, err := s.db.Query(`SELECT uid, coalesce(nullif(realName,''),nullif(nick,''),'') FROM tbuser_profile_v2`)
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
	if progress != nil {
		progress("解析图片信息", 0, len(out))
	}
	for i := range out {
		if progress != nil && i%128 == 0 {
			progress("解析图片信息", i, len(out))
		}
		if out[i].kind == 2 || strings.Contains(out[i].text, "[图片]") {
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
	}
	return out, nil
}

type attachment struct {
	name, path, remote string
	image              bool
}

var embeddedRemote = regexp.MustCompile(`!?\[([^\]]*)\]\((https://[^\s)]+)\)`)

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
	if p := mapValue(data, "blurredPath"); p != "" {
		out = append(out, attachment{name: filepath.Base(p), path: p})
	}
	out = append(out, x.images...)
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
