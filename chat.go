package main

import (
	"database/sql"
	"encoding/json"
	"errors"

	"fmt"

	"net/url"

	"path/filepath"

	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type chatMessage struct {
	ID             any    `json:"id"`
	CID            string `json:"cid"`
	SenderID       any    `json:"sender_id"`
	SenderName     string `json:"sender_name"`
	ContentType    int    `json:"content_type"`
	Text           string `json:"text"`
	CreatedAt      int64  `json:"created_at"`
	CreatedAtStr   string `json:"created_at_str"`
	RawContent     string `json:"raw_content"`
	RawAttachments string `json:"raw_attachments"`
}
type chatConversation struct {
	CID         string `json:"cid"`
	Title       string `json:"title"`
	Type        int    `json:"type"`
	MemberCount int    `json:"member_count"`
	LastModify  int64  `json:"last_modify"`
}
type chatStore struct {
	db     *sql.DB
	tables []string
}

func openChatDB(path string) (*chatStore, error) {
	abs, e := filepath.Abs(path)
	if e != nil {
		return nil, e
	}
	u := url.URL{Scheme: "file", Opaque: filepath.ToSlash(abs)}
	db, e := sql.Open("sqlite", u.String()+"?mode=ro")
	if e != nil {
		return nil, e
	}
	db.SetMaxOpenConns(1)
	var ok string
	if e = db.QueryRow("PRAGMA quick_check").Scan(&ok); e != nil || ok != "ok" {
		db.Close()
		return nil, fmt.Errorf("SQLite 检查失败: %s %v", ok, e)
	}
	rows, e := db.Query(`SELECT name FROM sqlite_master WHERE type='table' AND name GLOB 'tbmsg_[0-9][0-9][0-9]' ORDER BY name`)
	if e != nil {
		db.Close()
		return nil, e
	}
	var tables []string
	for rows.Next() {
		var t string
		if e = rows.Scan(&t); e != nil {
			break
		}
		tables = append(tables, t)
	}
	if e == nil {
		e = rows.Err()
	}
	rows.Close()
	if e != nil || len(tables) == 0 {
		db.Close()
		return nil, errors.New("数据库没有可读取的消息分表")
	}
	return &chatStore{db, tables}, nil
}
func (s *chatStore) conversations(limit, offset int, keyword string) ([]chatConversation, int, error) {
	var total int
	pattern := "%" + keyword + "%"
	e := s.db.QueryRow(`SELECT count(*) FROM tbconversation WHERE status=1 AND coalesce(title,'') LIKE ?`, pattern).Scan(&total)
	if e != nil {
		return nil, 0, e
	}
	rows, e := s.db.Query(`SELECT cid, coalesce(title,''), coalesce(type,0), coalesce(memberCount,0), coalesce(lastModify,0) FROM tbconversation WHERE status=1 AND coalesce(title,'') LIKE ? ORDER BY top DESC,lastModify DESC LIMIT ? OFFSET ?`, pattern, limit, offset)
	if e != nil {
		return nil, 0, e
	}
	defer rows.Close()
	out := []chatConversation{}
	for rows.Next() {
		var c chatConversation
		if e = rows.Scan(&c.CID, &c.Title, &c.Type, &c.MemberCount, &c.LastModify); e != nil {
			return nil, 0, e
		}
		out = append(out, c)
	}
	return out, total, rows.Err()
}
func messageText(kind int, raw string) string {
	var data map[string]any
	if json.Unmarshal([]byte(raw), &data) != nil {
		return raw
	}
	get := func(m map[string]any, k string) string { s, _ := m[k].(string); return s }
	switch kind {
	case 2:
		return "[图片]"
	case 300:
		return "[语音]"
	case 501:
		return "[文件]"
	case 1101:
		return "[通话记录]"
	}
	if kind == 1 {
		return get(data, "text")
	}
	ext := map[string]any{}
	if a, ok := data["attachments"].([]any); ok && len(a) > 0 {
		if x, ok := a[0].(map[string]any); ok {
			switch v := x["extension"].(type) {
			case map[string]any:
				ext = v
			case string:
				json.Unmarshal([]byte(v), &ext)
			}
		}
	}
	for _, k := range []string{"markdown", "searchDesc", "desc", "title", "interactiveCardLastMessage"} {
		if v := get(ext, k); v != "" {
			return v
		}
	}
	return get(data, "text")
}
func (s *chatStore) messages(cid, keyword string, limit, offset int, since, until int64) ([]chatMessage, int, error) {
	parts := make([]string, 0, len(s.tables))
	args := []any{}
	for _, table := range s.tables {
		where := ` WHERE coalesce(recallStatus,0)=0`
		if cid != "" {
			where += ` AND cid=?`
			args = append(args, cid)
		}
		if since > 0 {
			where += ` AND createdAt>?`
			args = append(args, since)
		}
		if until > 0 {
			where += ` AND createdAt<=?`
			args = append(args, until)
		}
		parts = append(parts, fmt.Sprintf(`SELECT mid,cid,senderId,contentType,content,attachments,createdAt FROM "%s"%s`, table, where))
	}
	query := strings.Join(parts, " UNION ALL ") // Parse before filtering so search covers extracted rich text.
	rows, e := s.db.Query(`SELECT mid,cid,senderId,coalesce(contentType,0),coalesce(content,''),coalesce(attachments,''),coalesce(createdAt,0) FROM (`+query+`) ORDER BY createdAt DESC`, args...)
	if e != nil {
		return nil, 0, e
	}
	defer rows.Close()
	all := []chatMessage{}
	for rows.Next() {
		var m chatMessage
		var id, sender sql.NullInt64
		if e = rows.Scan(&id, &m.CID, &sender, &m.ContentType, &m.RawContent, &m.RawAttachments, &m.CreatedAt); e != nil {
			return nil, 0, e
		}
		if id.Valid {
			m.ID = id.Int64
		}
		if sender.Valid {
			m.SenderID = sender.Int64
		}
		m.Text = messageText(m.ContentType, m.RawContent)
		if keyword != "" && !strings.Contains(strings.ToLower(m.Text), strings.ToLower(keyword)) {
			continue
		}
		if m.CreatedAt > 0 {
			m.CreatedAtStr = time.UnixMilli(m.CreatedAt).Local().Format("2006-01-02 15:04:05")
		}
		all = append(all, m)
	}
	if e = rows.Err(); e != nil {
		return nil, 0, e
	}
	total := len(all)
	if offset >= total {
		return []chatMessage{}, total, nil
	}
	end := offset + limit
	if end > total {
		end = total
	}
	out := all[offset:end] // Conversation pages are chronological, like dingwave.
	if cid != "" {
		for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
			out[i], out[j] = out[j], out[i]
		}
	}
	return out, total, nil
}
