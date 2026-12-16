package main

import (
	"context"
	"database/sql"
	"embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

//go:embed web/*
var webFiles embed.FS

// webPort 是网页服务默认端口；被占用时退回随机端口。
const webPort = 52745

type webConversation struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Latest   string `json:"latest"`
	Count    int    `json:"count"`
	Preview  string `json:"preview,omitempty"`
	AvatarID string `json:"avatar_id,omitempty"`
}
type pageCursor struct {
	Timestamp int64  `json:"t"`
	Key       string `json:"k"`
}
type searchMatch struct {
	Key       string `json:"key"`
	Timestamp int64  `json:"timestamp"`
}
type globalSearchGroup struct {
	ConversationID   string `json:"conversation_id"`
	ConversationName string `json:"conversation_name"`
	ConversationKind string `json:"conversation_kind"`
	AvatarID         string `json:"avatar_id,omitempty"`
	MatchCount       int    `json:"match_count"`
	LatestTimestamp  int64  `json:"latest_timestamp"`
	FirstKey         string `json:"first_key,omitempty"`
	FirstSender      string `json:"first_sender,omitempty"`
	FirstSnippet     string `json:"first_snippet,omitempty"`
}
type globalSearchMessage struct {
	Key       string `json:"key"`
	Sender    string `json:"sender"`
	SenderID  string `json:"sender_id,omitempty"`
	Timestamp int64  `json:"timestamp"`
	Snippet   string `json:"snippet"`
}
type globalSearchResult struct {
	Conversations []webConversation   `json:"conversations"`
	Groups        []globalSearchGroup `json:"groups"`
}
type messagePage struct {
	Messages []storedMessage `json:"messages"`
	Next     string          `json:"next"`
	SelfUID  string          `json:"self_uid,omitempty"`
}

func loadAvatarKeys(db *sql.DB) map[string]bool {
	keys := map[string]bool{}
	if arows, err := db.Query(`SELECT uid FROM avatars`); err == nil {
		for arows.Next() {
			var k string
			if arows.Scan(&k) == nil {
				keys[k] = true
			}
		}
		arows.Close()
	}
	return keys
}

func conversationAvatarID(kind, id, uid string, keys map[string]bool) string {
	key := ""
	if kind == "群聊" {
		key = "g:" + id
	} else if parts := strings.Split(id, ":"); len(parts) == 2 {
		switch {
		case parts[0] == uid:
			key = parts[1]
		case parts[1] == uid:
			key = parts[0]
		default:
			key = parts[0]
		}
	}
	if keys[key] {
		return key
	}
	return ""
}

func sqlConversations(db *sql.DB, uid, q string) ([]webConversation, error) {
	q = strings.TrimSpace(q)
	baseSelect := `SELECT c.id,c.name,c.kind,coalesce(l.timestamp,0) AS message_time,(SELECT count(*) FROM messages m WHERE m.conversation_id=c.id),coalesce(l.sender,''),coalesce(l.body,''),coalesce(l.notice,0) FROM conversations c LEFT JOIN messages l ON l.key=(SELECT m.key FROM messages m WHERE m.conversation_id=c.id ORDER BY m.timestamp DESC,m.key DESC LIMIT 1)`
	query := baseSelect + ` ORDER BY message_time DESC,c.id`
	var args []any
	var filterSet map[string]bool
	if q != "" {
		ids, err := matchedConversationIDs(db, q)
		if err != nil {
			return nil, err
		}
		if len(ids) == 0 {
			return []webConversation{}, nil
		}
		if len(ids) <= 500 {
			placeholders := make([]string, len(ids))
			args = make([]any, len(ids))
			for i, id := range ids {
				placeholders[i] = "?"
				args[i] = id
			}
			query = baseSelect + ` WHERE c.id IN (` + strings.Join(placeholders, ",") + `) ORDER BY message_time DESC,c.id`
		} else {
			filterSet = make(map[string]bool, len(ids))
			for _, id := range ids {
				filterSet[id] = true
			}
		}
	}
	rows, e := db.Query(query, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []webConversation{}
	for rows.Next() {
		var c webConversation
		var ts int64
		var sender, body string
		var notice int
		if e = rows.Scan(&c.ID, &c.Name, &c.Kind, &ts, &c.Count, &sender, &body, &notice); e != nil {
			return nil, e
		}
		if filterSet != nil && !filterSet[c.ID] {
			continue
		}
		if ts > 0 {
			c.Latest = time.UnixMilli(ts).Local().Format(time.RFC3339)
		}
		if body != "" {
			clean := previewBody(body)
			if clean != "" {
				if c.Kind == "群聊" && notice == 0 && sender != "" {
					clean = sender + ": " + clean
				}
				c.Preview = previewText(clean)
			}
		}
		out = append(out, c)
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	keys := loadAvatarKeys(db)
	for i := range out {
		out[i].AvatarID = conversationAvatarID(out[i].Kind, out[i].ID, uid, keys)
	}
	return out, nil
}

func snippetAround(body, q string) string {
	clean := previewBody(body)
	if clean == "" {
		clean = strings.TrimSpace(body)
	}
	clean = strings.Join(strings.Fields(clean), " ")
	runes := []rune(clean)
	const maxRunes = 80
	if len(runes) <= maxRunes {
		return clean
	}
	lowerClean := strings.ToLower(clean)
	lowerQ := strings.ToLower(strings.TrimSpace(q))
	idx := -1
	if lowerQ != "" {
		if byteIdx := strings.Index(lowerClean, lowerQ); byteIdx >= 0 {
			idx = utf8.RuneCountInString(lowerClean[:byteIdx])
		}
	}
	if idx < 0 || idx < 24 {
		return string(runes[:maxRunes]) + "…"
	}
	start := idx - 20
	end := start + maxRunes
	if end > len(runes) {
		end = len(runes)
		start = max(0, end-maxRunes)
	}
	prefix := ""
	if start > 0 {
		prefix = "…"
	}
	suffix := ""
	if end < len(runes) {
		suffix = "…"
	}
	return prefix + string(runes[start:end]) + suffix
}

func sqlGlobalSearch(db *sql.DB, uid, q string, limit int) (globalSearchResult, error) {
	out := globalSearchResult{
		Conversations: []webConversation{},
		Groups:        []globalSearchGroup{},
	}
	q = strings.TrimSpace(q)
	if q == "" {
		return out, nil
	}
	if limit < 1 || limit > 100 {
		limit = 50
	}
	convs, err := sqlConversations(db, uid, q)
	if err != nil {
		return out, err
	}
	if len(convs) > 12 {
		convs = convs[:12]
	}
	out.Conversations = convs

	pattern := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q) + "%"
	senders, err := matchedSenderNames(db, q)
	if err != nil {
		return out, err
	}
	if len(senders) > 200 {
		senders = senders[:200]
	}
	rows, err := queryGlobalSearchGroups(context.Background(), db, q, pattern, senders, limit)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var g globalSearchGroup
		if err = rows.Scan(&g.ConversationID, &g.ConversationName, &g.ConversationKind, &g.MatchCount, &g.LatestTimestamp); err != nil {
			rows.Close()
			return out, err
		}
		out.Groups = append(out.Groups, g)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return out, err
	}
	keys := loadAvatarKeys(db)
	for i := range out.Groups {
		out.Groups[i].AvatarID = conversationAvatarID(out.Groups[i].ConversationKind, out.Groups[i].ConversationID, uid, keys)
		if out.Groups[i].MatchCount == 1 {
			msgs, err := sqlGlobalSearchConversationMessages(db, out.Groups[i].ConversationID, q, 1)
			if err == nil && len(msgs) > 0 {
				out.Groups[i].FirstKey = msgs[0].Key
				out.Groups[i].FirstSender = msgs[0].Sender
				out.Groups[i].FirstSnippet = msgs[0].Snippet
			}
		}
	}
	return out, nil
}

func queryGlobalSearchGroups(ctx context.Context, db *sql.DB, q, pattern string, senders []string, limit int) (*sql.Rows, error) {
	senderCondM, senderArgsM := buildSenderMatchClause("m.sender", pattern, senders)
	likeSQL := `SELECT m.conversation_id,c.name,c.kind,COUNT(*),MAX(m.timestamp) FROM messages m JOIN conversations c ON c.id=m.conversation_id WHERE m.body LIKE ? ESCAPE '\' OR ` + senderCondM + ` GROUP BY m.conversation_id ORDER BY MAX(m.timestamp) DESC,c.id LIMIT ?`
	likeArgs := append(append([]any{pattern}, senderArgsM...), limit)
	if utf8.RuneCountInString(q) >= 3 {
		ftsTerm := `"` + strings.ReplaceAll(q, `"`, `""`) + `"`
		senderCondBare, senderArgsBare := buildSenderMatchClause("sender", pattern, senders)
		ftsSQL := `WITH matched(rid) AS (SELECT rowid FROM messages_fts WHERE messages_fts MATCH ? UNION SELECT rowid FROM messages WHERE ` + senderCondBare + `) SELECT m.conversation_id,c.name,c.kind,COUNT(*),MAX(m.timestamp) FROM matched h JOIN messages m ON m.rowid=h.rid JOIN conversations c ON c.id=m.conversation_id WHERE m.body LIKE ? ESCAPE '\' OR ` + senderCondM + ` GROUP BY m.conversation_id ORDER BY MAX(m.timestamp) DESC,c.id LIMIT ?`
		ftsArgs := make([]any, 0, 1+len(senderArgsBare)+1+len(senderArgsM)+1)
		ftsArgs = append(ftsArgs, ftsTerm)
		ftsArgs = append(ftsArgs, senderArgsBare...)
		ftsArgs = append(ftsArgs, pattern)
		ftsArgs = append(ftsArgs, senderArgsM...)
		ftsArgs = append(ftsArgs, limit)
		rows, err := db.QueryContext(ctx, ftsSQL, ftsArgs...)
		if err == nil {
			return rows, nil
		}
	}
	return db.QueryContext(ctx, likeSQL, likeArgs...)
}

// queryGlobalSearchFastPreview 快速扫描最新命中的若干条消息，收集前 maxGroups 个不同会话用于首屏瀑布展示。
func queryGlobalSearchFastPreview(ctx context.Context, db *sql.DB, uid, q, pattern string, senders []string, keys map[string]bool, maxGroups int) ([]globalSearchGroup, error) {
	if maxGroups < 1 {
		maxGroups = 5
	}
	senderCondM, senderArgsM := buildSenderMatchClause("m.sender", pattern, senders)
	var rows *sql.Rows
	var err error
	const scanCap = 120
	if utf8.RuneCountInString(q) >= 3 {
		ftsTerm := `"` + strings.ReplaceAll(q, `"`, `""`) + `"`
		senderCondBare, senderArgsBare := buildSenderMatchClause("sender", pattern, senders)
		ftsSQL := `WITH matched(rid) AS (SELECT rowid FROM messages_fts WHERE messages_fts MATCH ? UNION SELECT rowid FROM messages WHERE ` + senderCondBare + `) SELECT m.conversation_id,c.name,c.kind,m.key,m.sender,m.timestamp,m.body FROM matched h JOIN messages m ON m.rowid=h.rid JOIN conversations c ON c.id=m.conversation_id WHERE m.body LIKE ? ESCAPE '\' OR ` + senderCondM + ` ORDER BY m.timestamp DESC,m.key DESC LIMIT ?`
		ftsArgs := make([]any, 0, 1+len(senderArgsBare)+1+len(senderArgsM)+1)
		ftsArgs = append(ftsArgs, ftsTerm)
		ftsArgs = append(ftsArgs, senderArgsBare...)
		ftsArgs = append(ftsArgs, pattern)
		ftsArgs = append(ftsArgs, senderArgsM...)
		ftsArgs = append(ftsArgs, scanCap)
		rows, err = db.QueryContext(ctx, ftsSQL, ftsArgs...)
	}
	if rows == nil {
		// 使用 messages_time(timestamp DESC) 顺序扫描最新消息，一旦凑满 maxGroups 个会话立即中止，避免扫全库。
		likeSQL := `SELECT m.conversation_id,c.name,c.kind,m.key,m.sender,m.timestamp,m.body FROM messages m JOIN conversations c ON c.id=m.conversation_id WHERE m.body LIKE ? ESCAPE '\' OR ` + senderCondM + ` ORDER BY m.timestamp DESC,m.key DESC LIMIT ?`
		likeArgs := append(append([]any{pattern}, senderArgsM...), scanCap)
		rows, err = db.QueryContext(ctx, likeSQL, likeArgs...)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]globalSearchGroup, 0, maxGroups)
	seen := make(map[string]int, maxGroups)
	for rows.Next() {
		var cid, cname, ckind, key, sender, body string
		var ts int64
		if err = rows.Scan(&cid, &cname, &ckind, &key, &sender, &ts, &body); err != nil {
			return out, err
		}
		if idx, ok := seen[cid]; ok {
			out[idx].MatchCount++
			continue
		}
		if len(out) >= maxGroups {
			break
		}
		seen[cid] = len(out)
		out = append(out, globalSearchGroup{
			ConversationID:   cid,
			ConversationName: cname,
			ConversationKind: ckind,
			AvatarID:         conversationAvatarID(ckind, cid, uid, keys),
			MatchCount:       1,
			LatestTimestamp:  ts,
			FirstKey:         key,
			FirstSender:      sender,
			FirstSnippet:     snippetAround(body, q),
		})
	}
	return out, rows.Err()
}

func streamGlobalSearch(w http.ResponseWriter, r *http.Request, db *sql.DB, uid string) {
	ctx := r.Context()
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit < 1 || limit > 100 {
		limit = 50
	}
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	flusher, _ := w.(http.Flusher)
	enc := json.NewEncoder(w)
	send := func(v any) bool {
		if ctx.Err() != nil {
			return false
		}
		if enc.Encode(v) != nil {
			return false
		}
		if flusher != nil {
			flusher.Flush()
		}
		return true
	}
	if q == "" {
		send(map[string]any{"type": "done"})
		return
	}

	// 第 1 波（毫秒级）：优先输出匹配的群组与人名会话。
	if convs, err := sqlConversations(db, uid, q); err == nil {
		if len(convs) > 12 {
			convs = convs[:12]
		}
		if !send(map[string]any{"type": "conversations", "items": convs}) {
			return
		}
	}

	pattern := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q) + "%"
	senders, err := matchedSenderNames(db, q)
	if err != nil || ctx.Err() != nil {
		return
	}
	if len(senders) > 200 {
		senders = senders[:200]
	}
	keys := loadAvatarKeys(db)

	// 第 2 波（首屏瀑布）：先快速返回最新命中的前 5 个聊天记录会话，避免用户干等全库统计。
	previewByID := map[string]globalSearchGroup{}
	if preview, err := queryGlobalSearchFastPreview(ctx, db, uid, q, pattern, senders, keys, 5); err == nil && len(preview) > 0 {
		for _, g := range preview {
			previewByID[g.ConversationID] = g
		}
		if !send(map[string]any{"type": "groups", "phase": "fast", "items": preview}) {
			return
		}
	}

	// 第 3 波（持续累加）：全量聚合剩余会话与精确条数，先关闭结果集再分批补齐单条摘要并流式推送，避免单连接池死锁。
	rows, err := queryGlobalSearchGroups(ctx, db, q, pattern, senders, limit)
	if err != nil {
		send(map[string]any{"type": "done"})
		return
	}
	allGroups := make([]globalSearchGroup, 0, limit)
	for rows.Next() {
		if ctx.Err() != nil {
			rows.Close()
			return
		}
		var g globalSearchGroup
		if err = rows.Scan(&g.ConversationID, &g.ConversationName, &g.ConversationKind, &g.MatchCount, &g.LatestTimestamp); err != nil {
			break
		}
		g.AvatarID = conversationAvatarID(g.ConversationKind, g.ConversationID, uid, keys)
		allGroups = append(allGroups, g)
	}
	rows.Close()

	const batchSize = 5
	for start := 0; start < len(allGroups); start += batchSize {
		if ctx.Err() != nil {
			return
		}
		end := start + batchSize
		if end > len(allGroups) {
			end = len(allGroups)
		}
		batch := allGroups[start:end]
		for i := range batch {
			if batch[i].MatchCount == 1 {
				if prev, ok := previewByID[batch[i].ConversationID]; ok && prev.FirstKey != "" {
					batch[i].FirstKey = prev.FirstKey
					batch[i].FirstSender = prev.FirstSender
					batch[i].FirstSnippet = prev.FirstSnippet
				} else if msgs, merr := sqlGlobalSearchConversationMessages(db, batch[i].ConversationID, q, 1); merr == nil && len(msgs) > 0 {
					batch[i].FirstKey = msgs[0].Key
					batch[i].FirstSender = msgs[0].Sender
					batch[i].FirstSnippet = msgs[0].Snippet
				}
			}
		}
		if !send(map[string]any{"type": "groups", "phase": "full", "items": batch}) {
			return
		}
	}
	send(map[string]any{"type": "done"})
}

func sqlGlobalSearchConversationMessages(db *sql.DB, convID, q string, limit int) ([]globalSearchMessage, error) {
	out := []globalSearchMessage{}
	convID = strings.TrimSpace(convID)
	q = strings.TrimSpace(q)
	if convID == "" || q == "" {
		return out, nil
	}
	if limit < 1 || limit > 200 {
		limit = 100
	}
	pattern := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q) + "%"
	senders, err := matchedSenderNames(db, q)
	if err != nil {
		return out, err
	}
	if len(senders) > 200 {
		senders = senders[:200]
	}
	senderCond, senderArgs := buildSenderMatchClause("sender", pattern, senders)
	likeSQL := `SELECT key,sender,sender_id,timestamp,body FROM messages WHERE conversation_id=? AND (body LIKE ? ESCAPE '\' OR ` + senderCond + `) ORDER BY timestamp DESC,key DESC LIMIT ?`
	likeArgs := append(append([]any{convID, pattern}, senderArgs...), limit)
	var rows *sql.Rows
	if utf8.RuneCountInString(q) >= 3 {
		ftsTerm := `"` + strings.ReplaceAll(q, `"`, `""`) + `"`
		ftsSQL := `SELECT key,sender,sender_id,timestamp,body FROM messages WHERE conversation_id=? AND (` + senderCond + ` OR rowid IN (SELECT rowid FROM messages_fts WHERE messages_fts MATCH ? AND body LIKE ? ESCAPE '\')) ORDER BY timestamp DESC,key DESC LIMIT ?`
		ftsArgs := append(append([]any{convID}, senderArgs...), ftsTerm, pattern, limit)
		rows, err = db.Query(ftsSQL, ftsArgs...)
		if err != nil {
			rows, err = db.Query(likeSQL, likeArgs...)
		}
	} else {
		rows, err = db.Query(likeSQL, likeArgs...)
	}
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var m globalSearchMessage
		var body string
		if err = rows.Scan(&m.Key, &m.Sender, &m.SenderID, &m.Timestamp, &body); err != nil {
			return out, err
		}
		m.Snippet = snippetAround(body, q)
		out = append(out, m)
	}
	return out, rows.Err()
}

var (
	previewHeadingRe = regexp.MustCompile(`^\s{0,3}#{1,6}\s+`)
	previewRuleRe    = regexp.MustCompile(`^\s*(?:---+|\*\*\*+)\s*$`)
	previewImageRe   = regexp.MustCompile(`!\[[^\]]*\]\([^)]+\)`)
	previewLinkRe    = regexp.MustCompile(`\[([^\]]*)\]\([^)]+\)`)
	previewHTMLTagRe = regexp.MustCompile(`(?i)</?(?:font|br)\b[^>]*>`)
	previewInlineRe  = regexp.MustCompile(`\*\*([^*]+)\*\*|` + "`([^`]+)`")
)

// previewBody 剥离引用块、Markdown 语法和样式标签，保留和钉钉列表一致的纯文本摘要。
func previewBody(s string) string {
	lines := strings.Split(strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n"), "\n")
	var reply, quoted []string
	for _, raw := range lines {
		t := strings.TrimSpace(raw)
		if t == "" || previewRuleRe.MatchString(t) {
			continue
		}
		if strings.HasPrefix(t, ">") {
			for strings.HasPrefix(t, ">") {
				t = strings.TrimSpace(strings.TrimPrefix(t, ">"))
			}
			if t != "" {
				quoted = append(quoted, t)
			}
			continue
		}
		reply = append(reply, t)
	}
	chosen := reply
	if len(chosen) == 0 {
		chosen = quoted
	}
	parts := make([]string, 0, len(chosen))
	for _, line := range chosen {
		line = previewHeadingRe.ReplaceAllString(line, "")
		line = previewImageRe.ReplaceAllString(line, "[图片]")
		line = previewLinkRe.ReplaceAllStringFunc(line, func(m string) string {
			sub := previewLinkRe.FindStringSubmatch(m)
			if len(sub) > 1 && strings.TrimSpace(sub[1]) != "" {
				return strings.TrimSpace(sub[1])
			}
			return "[链接]"
		})
		line = previewHTMLTagRe.ReplaceAllString(line, " ")
		line = previewInlineRe.ReplaceAllString(line, "$1$2")
		line = strings.TrimSpace(line)
		if line != "" {
			parts = append(parts, line)
		}
	}
	return strings.Join(parts, " ")
}

// previewText 把最后一条消息压成一行摘要，避免列表接口返回整段正文。
func previewText(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 120 {
		return string(r[:120]) + "…"
	}
	return s
}
func sqlSearchMessages(db *sql.DB, id, q string, limit int) ([]searchMatch, error) {
	out := []searchMatch{}
	q = strings.TrimSpace(q)
	if id == "" || q == "" {
		return out, nil
	}
	if limit < 1 || limit > 1000 {
		limit = 500
	}
	pattern := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q) + "%"
	likeQuery := `SELECT key,timestamp FROM messages WHERE conversation_id=? AND (body LIKE ? ESCAPE '\' OR sender LIKE ? ESCAPE '\') ORDER BY timestamp,key LIMIT ?`
	likeArgs := []any{id, pattern, pattern, limit}
	query, args := likeQuery, likeArgs
	if utf8.RuneCountInString(q) >= 3 {
		query = `SELECT key,timestamp FROM messages WHERE conversation_id=? AND (sender LIKE ? ESCAPE '\' OR rowid IN (SELECT f.rowid FROM messages_fts f WHERE messages_fts MATCH ?) AND body LIKE ? ESCAPE '\') ORDER BY timestamp,key LIMIT ?`
		args = []any{id, pattern, `"` + strings.ReplaceAll(q, `"`, `""`) + `"`, pattern, limit}
	}
	rows, e := db.Query(query, args...)
	if e != nil && len(args) > len(likeArgs) {
		// 特殊字符可能导致 FTS 语法错误，回退到 LIKE。
		rows, e = db.Query(likeQuery, likeArgs...)
	}
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	for rows.Next() {
		var m searchMatch
		if e = rows.Scan(&m.Key, &m.Timestamp); e != nil {
			return nil, e
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func sqlMessages(db *sql.DB, id, after, around string, limit int) (messagePage, error) {
	out := messagePage{Messages: []storedMessage{}}
	if id == "" {
		return out, fmt.Errorf("缺少会话 ID")
	}
	if limit < 1 || limit > 100 {
		limit = 50
	}
	const selectCols = `SELECT key,conversation_id,sender,sender_id,timestamp,body,coalesce(content_type,0),coalesce(reactions,''),coalesce(notice,0),coalesce(reply_to,''),edited,CASE WHEN content_type IN (102,1101,1500,2900,2950) THEN coalesce((SELECT raw_content FROM message_source WHERE message_key=messages.key),'') ELSE '' END FROM messages WHERE conversation_id=?`
	scanMsg := func(rows *sql.Rows) ([]storedMessage, error) {
		list := []storedMessage{}
		for rows.Next() {
			var m storedMessage
			var reactions, rawSource string
			var notice int
			if e := rows.Scan(&m.Key, &m.Conversation, &m.Sender, &m.SenderID, &m.Timestamp, &m.Body, &m.ContentType, &reactions, &notice, &m.ReplyTo, &m.Edited, &rawSource); e != nil {
				return nil, e
			}
			m.Notice = notice != 0
			if m.ContentType == 1101 && m.Body == "[通话记录]" && json.Valid([]byte(rawSource)) {
				m.Body = messageText(1101, rawSource)
			}
			if rawSource != "" && m.ContentType == 1500 {
				record := forwardedPreview(forwardedAttachments(rawSource), m.Body)
				m.Body, m.ForwardedSummary = record.Title, record.Summary
			}
			m.LinkTitle, m.LinkURL = cardLinkDetails(rawSource, m.ContentType)
			if reactions != "" {
				_ = json.Unmarshal([]byte(reactions), &m.Reactions)
			}
			m.Assets = []storedAsset{}
			list = append(list, m)
		}
		return list, rows.Err()
	}

	if around != "" {
		var ts int64
		var key string
		if e := db.QueryRow(`SELECT timestamp,key FROM messages WHERE conversation_id=? AND key=?`, id, around).Scan(&ts, &key); e != nil {
			return out, fmt.Errorf("未找到定位消息")
		}
		afterLimit := (limit - 1) / 2
		var newer []storedMessage
		if afterLimit > 0 {
			nrows, e := db.Query(selectCols+` AND (timestamp,key)>(?,?) ORDER BY timestamp ASC,key ASC LIMIT ?`, id, ts, key, afterLimit)
			if e != nil {
				return out, e
			}
			newer, e = scanMsg(nrows)
			nrows.Close()
			if e != nil {
				return out, e
			}
			for i, j := 0, len(newer)-1; i < j; i, j = i+1, j-1 {
				newer[i], newer[j] = newer[j], newer[i]
			}
		}
		beforeLimit := limit - len(newer)
		if beforeLimit < 1 {
			beforeLimit = 1
		}
		brows, e := db.Query(selectCols+` AND (timestamp,key)<=(?,?) ORDER BY timestamp DESC,key DESC LIMIT ?`, id, ts, key, beforeLimit+1)
		if e != nil {
			return out, e
		}
		older, e := scanMsg(brows)
		brows.Close()
		if e != nil {
			return out, e
		}
		hasMore := len(older) > beforeLimit
		if hasMore {
			older = older[:beforeLimit]
		}
		out.Messages = append(newer, older...)
		if hasMore && len(out.Messages) > 0 {
			last := out.Messages[len(out.Messages)-1]
			b, _ := json.Marshal(pageCursor{last.Timestamp, last.Key})
			out.Next = base64.RawURLEncoding.EncodeToString(b)
		}
	} else {
		args := []any{id}
		where := ""
		if after != "" {
			b, e := base64.RawURLEncoding.DecodeString(after)
			if e != nil {
				return out, fmt.Errorf("无效游标")
			}
			var c pageCursor
			if e = json.Unmarshal(b, &c); e != nil || c.Key == "" {
				return out, fmt.Errorf("无效游标")
			}
			where = " AND (timestamp,key)<(?,?)"
			args = append(args, c.Timestamp, c.Key)
		}
		args = append(args, limit+1)
		rows, e := db.Query(selectCols+where+` ORDER BY timestamp DESC,key DESC LIMIT ?`, args...)
		if e != nil {
			return out, e
		}
		list, e := scanMsg(rows)
		rows.Close()
		if e != nil {
			return out, e
		}
		out.Messages = list
		if len(out.Messages) > limit {
			out.Messages = out.Messages[:limit]
			last := out.Messages[len(out.Messages)-1]
			b, _ := json.Marshal(pageCursor{last.Timestamp, last.Key})
			out.Next = base64.RawURLEncoding.EncodeToString(b)
		}
	}
	if len(out.Messages) > 0 {
		keys := make([]string, len(out.Messages))
		for i := range out.Messages {
			keys[i] = out.Messages[i].Key
		}
		byKey, err := loadAssetsByMessageKeys(db, keys)
		if err != nil {
			return out, err
		}
		for i := range out.Messages {
			if list := byKey[out.Messages[i].Key]; len(list) > 0 {
				out.Messages[i].Assets = list
			}
		}
	}
	return out, nil
}
func webHandler(root *os.Root, db *sql.DB, uid string) http.Handler {
	return webHandlerWithToken(root, db, uid, "")
}

func webHandlerWithToken(root *os.Root, db *sql.DB, uid, token string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		b, _ := webFiles.ReadFile("web/index.html")
		w.Write(b)
	})
	for _, name := range []string{"app.js", "admin.js", "markdown.js", "service_docs.js", "theme.js", "style.css", "favicon.svg"} {
		n := name
		mux.HandleFunc("/"+n, func(w http.ResponseWriter, r *http.Request) {
			b, _ := webFiles.ReadFile("web/" + n)
			switch {
			case strings.HasSuffix(n, ".js"):
				w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			case strings.HasSuffix(n, ".svg"):
				w.Header().Set("Content-Type", "image/svg+xml")
			default:
				w.Header().Set("Content-Type", "text/css; charset=utf-8")
			}
			w.Write(b)
		})
	}
	mux.HandleFunc("/api/conversations", func(w http.ResponseWriter, r *http.Request) {
		v, e := sqlConversations(db, uid, r.URL.Query().Get("q"))
		if e != nil {
			http.Error(w, "读取会话失败", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(v)
	})
	mux.HandleFunc("/api/messages", func(w http.ResponseWriter, r *http.Request) {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		v, e := sqlMessages(db, r.URL.Query().Get("id"), r.URL.Query().Get("before"), r.URL.Query().Get("around"), limit)
		if e != nil {
			http.Error(w, "读取消息失败", 400)
			return
		}
		v.SelfUID = uid
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(v)
	})
	mux.HandleFunc("GET /api/forwarded", func(w http.ResponseWriter, r *http.Request) {
		record, err := readForwardedRecord(r.Context(), db, r.URL.Query().Get("id"), r.URL.Query().Get("key"))
		if err == sql.ErrNoRows {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, "读取转发记录失败", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(record)
	})
	mux.HandleFunc("/api/search", func(w http.ResponseWriter, r *http.Request) {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		items, e := sqlSearchMessages(db, r.URL.Query().Get("id"), r.URL.Query().Get("q"), limit)
		if e != nil {
			http.Error(w, "搜索消息失败", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(map[string]any{"matches": items, "total": len(items)})
	})
	mux.HandleFunc("/api/global-search", func(w http.ResponseWriter, r *http.Request) {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		res, e := sqlGlobalSearch(db, uid, r.URL.Query().Get("q"), limit)
		if e != nil {
			http.Error(w, "全局搜索失败", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(res)
	})
	mux.HandleFunc("/api/global-search/stream", func(w http.ResponseWriter, r *http.Request) {
		streamGlobalSearch(w, r, db, uid)
	})
	mux.HandleFunc("/api/global-search/messages", func(w http.ResponseWriter, r *http.Request) {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		items, e := sqlGlobalSearchConversationMessages(db, r.URL.Query().Get("id"), r.URL.Query().Get("q"), limit)
		if e != nil {
			http.Error(w, "读取会话匹配消息失败", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(map[string]any{"messages": items, "total": len(items)})
	})
	mux.HandleFunc("/api/avatar", func(w http.ResponseWriter, r *http.Request) {
		var p string
		if e := db.QueryRow(`SELECT local_path FROM avatars WHERE uid=?`, r.URL.Query().Get("id")).Scan(&p); e != nil || p == "" || !fs.ValidPath(p) || strings.ContainsAny(p, `\:`) {
			http.NotFound(w, r)
			return
		}
		f, e := root.Open(p)
		if e != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		info, e := f.Stat()
		if e != nil || !info.Mode().IsRegular() {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", mime.TypeByExtension(filepath.Ext(p)))
		w.Header().Set("Cache-Control", "public, max-age=86400")
		http.ServeContent(w, r, info.Name(), info.ModTime(), f)
	})
	mux.HandleFunc("/api/asset", func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("id")
		full := r.URL.Query().Get("full") == "1"
		var p, kind, remoteURL string
		if r.URL.Query().Get("thumb") == "1" {
			if e := db.QueryRow(`SELECT coalesce((SELECT local_path FROM thumbnails WHERE asset_id=a.id),a.local_path), a.kind, coalesce(r.url,'') FROM assets a LEFT JOIN asset_remote r ON r.asset_id=a.id WHERE a.id=?`, id).Scan(&p, &kind, &remoteURL); e != nil {
				http.NotFound(w, r)
				return
			}
		} else {
			if e := db.QueryRow(`SELECT a.local_path, a.kind, coalesce(r.url,'') FROM assets a LEFT JOIN asset_remote r ON r.asset_id=a.id WHERE a.id=?`, id).Scan(&p, &kind, &remoteURL); e != nil {
				http.NotFound(w, r)
				return
			}
		}
		if kind == "image" && remoteURL != "" && (p == "" || (full && isSmallLocalImage(root, p))) {
			if data, ct, err := fetchRemoteOriginalImage(r.Context(), remoteAssetClient(), remoteURL); err == nil {
				w.Header().Set("Content-Type", ct)
				w.Header().Set("X-Asset-Source", "remote")
				w.Write(data)
				return
			}
		}
		if p == "" || !fs.ValidPath(p) || strings.ContainsAny(p, `\:`) {
			http.NotFound(w, r)
			return
		}
		f, e := root.Open(p)
		if e != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		info, e := f.Stat()
		if e != nil || !info.Mode().IsRegular() {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("X-Asset-Source", "local")
		w.Header().Set("Content-Disposition", "attachment")
		http.ServeContent(w, r, info.Name(), info.ModTime(), f)
	})
	mux.HandleFunc("/api/admin", adminGet)
	mux.HandleFunc("/api/admin/metrics", adminMetricsHandler)
	mux.HandleFunc("/api/admin/config", adminSave)
	mux.HandleFunc("/api/admin/action", adminAction)
	mux.HandleFunc("/api/admin/backup", func(w http.ResponseWriter, r *http.Request) {
		filename := defaultBackupName(time.Now())
		lw := &lazyZipWriter{w: w, filename: filename}
		if _, err := writeFullBackup(lw, db, root.Name(), configDir()); err != nil && !lw.started {
			http.Error(w, "生成全量备份失败: "+err.Error(), http.StatusInternalServerError)
		}
	})
	registerWebServiceAdminRoutes(mux, db, token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, e := net.SplitHostPort(r.Host)
		if e != nil || host != "127.0.0.1" {
			http.Error(w, "invalid host", 403)
			return
		}
		if r.Method == "POST" {
			if r.URL.Path != "/api/admin/config" && r.URL.Path != "/api/admin/action" && r.URL.Path != "/api/admin/service/call" {
				http.Error(w, "method not allowed", 405)
				return
			}
			if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
				http.Error(w, "unsupported content type", 415)
				return
			}
			if o := r.Header.Get("Origin"); o != "" && o != "http://"+r.Host {
				http.Error(w, "invalid origin", 403)
				return
			}
		} else if r.Method != "GET" {
			http.Error(w, "method not allowed", 405)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' blob:; style-src 'self'; script-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'")
		mux.ServeHTTP(w, r)
	})
}

// isSmallLocalImage 判断本地缓存的图片是否缺失或仅为小尺寸缩略图，以决定放大时是否尝试动态拉取远程高清原图。
func isSmallLocalImage(root *os.Root, relPath string) bool {
	if relPath == "" || !fs.ValidPath(relPath) || strings.ContainsAny(relPath, `\:`) {
		return true
	}
	f, err := root.Open(relPath)
	if err != nil {
		return true
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err == nil {
		return cfg.Width < 800 && cfg.Height < 800
	}
	info, err := f.Stat()
	if err != nil {
		return true
	}
	return info.Size() < 48*1024
}

type lazyZipWriter struct {
	w        http.ResponseWriter
	filename string
	started  bool
}

func (l *lazyZipWriter) Write(p []byte) (int, error) {
	if !l.started {
		l.started = true
		l.w.Header().Set("Content-Type", "application/zip")
		l.w.Header().Set("Content-Disposition", `attachment; filename="`+l.filename+`"`)
	}
	return l.w.Write(p)
}

func runWeb() error {
	st, err := getStatus()
	if err != nil || !st.Running {
		fmt.Println("后台服务未运行，正在自动启动…")
		if err = startWorkerOutput(false); err != nil {
			return err
		}
		st, err = getStatus()
		if err != nil {
			return err
		}
	}
	u := st.WebURL
	if u == "" {
		u = fmt.Sprintf("http://127.0.0.1:%d/", webPort)
	}
	fmt.Println("正在打开本地聊天页面，若浏览器未自动弹出请复制以下地址：")
	fmt.Println(u)
	openBrowser(u)
	return nil
}
