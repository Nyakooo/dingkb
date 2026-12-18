package main

import (
	"database/sql"
	"encoding/json"
	"errors"

	"fmt"

	"net/url"

	"path/filepath"

	"regexp"
	"strconv"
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
	// 流式读取消息期间，另一条只读连接用于查询图片。
	db.SetMaxOpenConns(2)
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
func cardLinkDetails(raw string, kind int) (string, string) {
	document := kind == 2900 || kind == 2950
	if kind != 102 && !document {
		return "", ""
	}
	var data struct {
		Attachments []struct {
			URL       string          `json:"url"`
			Title     string          `json:"title"`
			Extension json.RawMessage `json:"extension"`
		} `json:"attachments"`
	}
	if json.Unmarshal([]byte(raw), &data) != nil || len(data.Attachments) == 0 {
		return "", ""
	}
	attachment := data.Attachments[0]
	extension := attachment.Extension
	var encoded string
	if json.Unmarshal(extension, &encoded) == nil {
		extension = []byte(encoded)
	}
	var fields struct {
		Title      string `json:"title"`
		Text       string `json:"text"`
		Desc       string `json:"desc"`
		SourceURL  string `json:"source_url"`
		SearchDesc string `json:"searchDesc"`
	}
	_ = json.Unmarshal(extension, &fields)
	title := strings.TrimSpace(fields.Title)
	if title == "" {
		title = strings.TrimSpace(fields.Text)
	}
	if title == "" {
		title = strings.TrimSpace(fields.Desc)
	}
	if title == "" {
		title = strings.TrimSpace(attachment.Title)
	}
	links := []string{attachment.URL, fields.SourceURL}
	if document {
		links = append(links, strings.Fields(fields.SearchDesc)...)
	}
	for _, link := range links {
		link = strings.TrimSpace(link)
		parsed, err := url.Parse(link)
		if err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Hostname() != "" {
			if document {
				if parsed.Scheme != "https" || parsed.Host != "alidocs.dingtalk.com" || parsed.User != nil || len(parsed.Path) <= 1 || strings.Contains(link, "\\") {
					continue
				}
				if strings.HasSuffix(fields.SearchDesc, link) {
					title = strings.TrimSpace(strings.TrimSuffix(fields.SearchDesc, link))
				}
			}
			return plainTemplateText(title), link
		}
	}
	return "", ""
}

func messageText(kind int, raw string, rowExtensions ...string) string {
	if raw == "" {
		return ""
	}
	if kind == 1 {
		var d struct {
			Text string `json:"text"`
		}
		if json.Unmarshal([]byte(raw), &d) != nil {
			return raw
		}
		return d.Text
	}
	var data map[string]any
	if json.Unmarshal([]byte(raw), &data) != nil {
		return raw
	}
	get := func(m map[string]any, k string) string { s, _ := m[k].(string); return s }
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
	meta := map[string]any{}
	if len(rowExtensions) > 0 && rowExtensions[0] != "" {
		json.Unmarshal([]byte(rowExtensions[0]), &meta)
	}
	switch kind {
	case 102:
		title := get(ext, "title")
		if title == "" {
			title = get(ext, "text")
		}
		if title == "" {
			title = get(ext, "desc")
		}
		link := ""
		if a, ok := data["attachments"].([]any); ok && len(a) > 0 {
			if m, ok := a[0].(map[string]any); ok {
				link = strings.TrimSpace(get(m, "url"))
				if title == "" {
					title = get(m, "title")
				}
			}
		}
		if link == "" {
			link = strings.TrimSpace(get(ext, "source_url"))
		}
		if strings.HasPrefix(link, "http://") || strings.HasPrefix(link, "https://") {
			label := strings.TrimSpace(title)
			if label == "" {
				label = link
			}
			return "[" + label + "](" + strings.ReplaceAll(link, ")", "%29") + ")"
		}
		if title != "" {
			return plainTemplateText(title)
		}
	case 1200, 1201, 1202:
		// 机器人消息可能将多个 Markdown 片段分别放在附件中。
		var fragments []string
		if list, ok := data["attachments"].([]any); ok {
			for _, value := range list {
				a, ok := value.(map[string]any)
				if !ok {
					continue
				}
				var fields map[string]any
				switch v := a["extension"].(type) {
				case map[string]any:
					fields = v
				case string:
					_ = json.Unmarshal([]byte(v), &fields)
				}
				if text := get(fields, "markdown"); strings.TrimSpace(text) != "" {
					fragments = append(fragments, plainTemplateText(text))
				}
			}
		}
		if len(fragments) > 0 {
			return strings.Join(fragments, "\n\n")
		}
	case 2:
		return "[图片]"
	case 202:
		if d := get(ext, "duration"); d != "" && d != "0" {
			return "[视频] " + d + "秒"
		}
		return "[视频]"
	case 300:
		return "[语音]"
	case 500:
		return namedAttachment(ext, "f_name", "[文件]")
	case 501:
		return "[文件]"
	case 503:
		return namedAttachment(ext, "f_name", "[文件夹]")
	case 600:
		return namedAttachment(ext, "name", "[名片]")
	case 1101:
		label := "通话记录"
		switch fmt.Sprint(ext["type"]) {
		case "1":
			label = "视频通话"
		case "0":
			label = "语音通话"
		}
		seconds, err := strconv.Atoi(fmt.Sprint(ext["duration"]))
		if err != nil || seconds < 0 {
			return "[" + label + "]"
		}
		if seconds == 0 && fmt.Sprint(ext["state"]) == "1" {
			return "[" + label + "] 未接通"
		}
		if seconds >= 3600 {
			return fmt.Sprintf("[%s] 通话时长 %02d:%02d:%02d", label, seconds/3600, seconds/60%60, seconds%60)
		}
		return fmt.Sprintf("[%s] 通话时长 %02d:%02d", label, seconds/60, seconds%60)
	case 1600:
		return namedAttachment(ext, "dingContent", "[DING]")
	case 2900, 2950:
		if s := localizedText(ext["LastMessageI18n"]); s != "" {
			return s
		}
		if s := localizedText(meta["LastMessageI18n"]); s != "" {
			return s
		}
	}
	for _, k := range []string{"markdown", "searchDesc", "desc", "title", "interactiveCardLastMessage", "biz_custom_desc", "biz_custom_title"} {
		for _, m := range []map[string]any{ext, meta} {
			if v := get(m, k); v != "" {
				return plainTemplateText(v)
			}
		}
	}
	if kind == 2900 || kind == 2950 {
		if get(meta, "msgNotifyCategory") == "work" {
			return "[钉钉工作通知]"
		}
		return "[卡片消息]"
	}
	return plainTemplateText(get(data, "text"))
}

func namedAttachment(ext map[string]any, key, label string) string {
	if v, _ := ext[key].(string); strings.TrimSpace(v) != "" {
		return label + " " + v
	}
	return label
}

// localizedText 从钉钉的 I18n 字段里按中文优先顺序取一条可读文本。
func localizedText(v any) string {
	var m map[string]any
	switch x := v.(type) {
	case string:
		if json.Unmarshal([]byte(x), &m) != nil {
			return ""
		}
	case map[string]any:
		m = x
	default:
		return ""
	}
	for _, k := range []string{"zh_CN", "zh_TW", "zh_HK", "en_US", "ja_JP", "th_TH", "vi_VN"} {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return plainTemplateText(s)
		}
	}
	for _, v := range m {
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			return plainTemplateText(s)
		}
	}
	return ""
}

var htmlBreak = regexp.MustCompile(`(?i)<br\s*/?>`)

// plainTemplateText 把模板通知里的 HTML 换行还原成普通换行。
func plainTemplateText(s string) string {
	return strings.TrimSpace(htmlBreak.ReplaceAllString(s, "\n"))
}

// systemNotice 判断消息是否为钉钉的群系统通知（如知识库文档更新或动态推送提示）。
func systemNotice(extension string) bool {
	if !strings.Contains(extension, "BIType") && !strings.Contains(extension, "msgSrcBizId") {
		return false
	}
	var m struct {
		BIType      string `json:"BIType"`
		MsgSrcBizID string `json:"msgSrcBizId"`
	}
	if json.Unmarshal([]byte(extension), &m) != nil {
		return false
	}
	for _, raw := range []string{m.BIType, m.MsgSrcBizID} {
		t := strings.ToLower(raw)
		if strings.Contains(t, "notify") || strings.Contains(t, "notice") || strings.Contains(t, "notification") {
			return true
		}
	}
	return false
}

func tableHasColumn(db *sql.DB, table, column string) bool {
	rows, err := db.Query(fmt.Sprintf(`PRAGMA table_info("%s")`, table))
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull, pk int
		var dflt any
		if rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk) == nil && strings.EqualFold(name, column) {
			return true
		}
	}
	return false
}

// selfOnlyNotice 判断是否为“仅你可见”的客户端提示（如文档权限变更）。
func selfOnlyNotice(text, senderID, uid string) bool {
	if !strings.Contains(text, "仅你可见") {
		return false
	}
	return uid == "" || senderID == uid
}

// noticeMarkdown 从通知的 attachments 卡片里取出带链接的 markdown。
func noticeMarkdown(attachments string) string {
	if !strings.Contains(attachments, "markdown") {
		return ""
	}
	var arr []json.RawMessage
	if json.Unmarshal([]byte(attachments), &arr) != nil {
		return ""
	}
	for _, raw := range arr {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			if md := markdownInAttachment(s); md != "" {
				return md
			}
			continue
		}
		var a struct {
			Extension json.RawMessage `json:"extension"`
		}
		if json.Unmarshal(raw, &a) == nil {
			if md := markdownInExtension(a.Extension); md != "" {
				return md
			}
		}
	}
	return ""
}

func markdownInAttachment(s string) string {
	var a struct {
		Extension json.RawMessage `json:"extension"`
	}
	if json.Unmarshal([]byte(s), &a) != nil {
		return ""
	}
	return markdownInExtension(a.Extension)
}

func markdownInExtension(raw json.RawMessage) string {
	var ext struct {
		Markdown string `json:"markdown"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &ext) != nil {
		return ""
	}
	return ext.Markdown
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
