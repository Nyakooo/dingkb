package main

import (
	"bytes"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type serviceConversation struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Latest  string `json:"latest,omitempty"`
	Count   int    `json:"count"`
	Preview string `json:"preview,omitempty"`
}

type serviceAsset struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Image     bool   `json:"image"`
	Available bool   `json:"available"`
}

type serviceMessage struct {
	Edited           bool             `json:"edited,omitempty"`
	LinkURL          string           `json:"link_url,omitempty"`
	Key              string           `json:"key"`
	ConversationID   string           `json:"conversation_id"`
	ConversationName string           `json:"conversation_name"`
	ConversationKind string           `json:"conversation_kind"`
	Sender           string           `json:"sender"`
	SenderID         string           `json:"sender_id,omitempty"`
	Timestamp        int64            `json:"timestamp"`
	Time             string           `json:"time"`
	Body             string           `json:"body"`
	ContentType      int              `json:"content_type,omitempty"`
	ForwardedSummary string           `json:"forwarded_summary,omitempty"`
	Notice           bool             `json:"notice,omitempty"`
	Reactions        []storedReaction `json:"reactions,omitempty"`
	Assets           []serviceAsset   `json:"assets,omitempty"`
}

type messageQuery struct {
	Cursor         string `json:"cursor,omitempty"`
	person         bool
	ConversationID string `json:"conversation_id,omitempty"`
	Conversation   string `json:"conversation,omitempty"`
	Kind           string `json:"kind,omitempty"`
	Sender         string `json:"sender,omitempty"`
	SenderID       string `json:"sender_id,omitempty"`
	Query          string `json:"q,omitempty"`
	Since          string `json:"since,omitempty"`
	Until          string `json:"until,omitempty"`
	IncludeNotice  bool   `json:"include_notice,omitempty"`
	Limit          int    `json:"limit,omitempty"`
	Order          string `json:"order,omitempty"`
}

type serviceCursor struct {
	pageCursor
	AsOf int64 `json:"a"`
}

type messageQueryResult struct {
	NextCursor string           `json:"next_cursor,omitempty"`
	Messages   []serviceMessage `json:"messages"`
	Count      int              `json:"count"`
	HasMore    bool             `json:"has_more"`
}

const serviceMessageSelect = `SELECT m.key,m.conversation_id,c.name,c.kind,m.sender,m.sender_id,m.timestamp,m.body,coalesce(m.reactions,''),coalesce(m.notice,0),m.content_type,m.edited,CASE WHEN m.content_type IN (102,1101,1500,2900,2950) THEN coalesce((SELECT raw_content FROM message_source WHERE message_key=m.key),'') ELSE '' END `

func scanServiceMessage(rows *sql.Rows) (serviceMessage, error) {
	var m serviceMessage
	var reactions, rawSource string
	var notice int
	err := rows.Scan(&m.Key, &m.ConversationID, &m.ConversationName, &m.ConversationKind, &m.Sender, &m.SenderID, &m.Timestamp, &m.Body, &reactions, &notice, &m.ContentType, &m.Edited, &rawSource)
	if err != nil {
		return m, err
	}
	m.Time = time.UnixMilli(m.Timestamp).Local().Format("2006-01-02 15:04:05")
	m.Notice = notice != 0
	if reactions != "" {
		_ = json.Unmarshal([]byte(reactions), &m.Reactions)
	}
	if m.ContentType == 1101 && m.Body == "[通话记录]" && json.Valid([]byte(rawSource)) {
		m.Body = messageText(1101, rawSource)
	}
	_, m.LinkURL = cardLinkDetails(rawSource, m.ContentType)
	if rawSource != "" && m.ContentType == 1500 {
		record := forwardedPreview(forwardedAttachments(rawSource), m.Body)
		m.ForwardedSummary = record.Summary
	}
	return m, nil
}

func normalizeKind(k string) string {
	switch strings.ToLower(strings.TrimSpace(k)) {
	case "", "all", "全部":
		return ""
	case "group", "群聊", "群组":
		return "群聊"
	case "direct", "private", "single", "person", "单聊", "个人":
		return "单聊"
	default:
		return strings.TrimSpace(k)
	}
}

func likePattern(q string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.TrimSpace(q)) + "%"
}

// parseTimeParam 支持相对时间（如 30m, 24h, 7d, 2w）、YYYY-MM-DD、RFC3339 与毫秒/秒时间戳。
func parseTimeParam(v string, now time.Time) (int64, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, nil
	}
	lower := strings.ToLower(v)
	if n := len(lower); n >= 2 {
		unit := lower[n-1]
		numStr := lower[:n-1]
		if num, err := strconv.Atoi(numStr); err == nil && num > 0 {
			switch unit {
			case 'm':
				return now.Add(-time.Duration(num) * time.Minute).UnixMilli(), nil
			case 'h':
				return now.Add(-time.Duration(num) * time.Hour).UnixMilli(), nil
			case 'd':
				return now.AddDate(0, 0, -num).UnixMilli(), nil
			case 'w':
				return now.AddDate(0, 0, -num*7).UnixMilli(), nil
			}
		}
	}
	if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
		if n < 1e11 {
			return n * 1000, nil
		}
		return n, nil
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, v, time.Local); err == nil {
			return t.UnixMilli(), nil
		}
	}
	return 0, fmt.Errorf("无法解析时间参数 %q（支持如 24h、7d、2026-05-01 或 RFC3339）", v)
}

func serviceListConversations(db *sql.DB, kind, q string, limit int) ([]serviceConversation, error) {
	if limit < 1 || limit > 200 {
		limit = 50
	}
	kind = normalizeKind(kind)
	q = strings.TrimSpace(q)
	var where []string
	var args []any
	if kind != "" {
		where = append(where, "c.kind=?")
		args = append(args, kind)
	}
	if q != "" {
		where = append(where, `c.name LIKE ? ESCAPE '\'`)
		args = append(args, likePattern(q))
	}
	clause := ""
	if len(where) > 0 {
		clause = " WHERE " + strings.Join(where, " AND ")
	}
	args = append(args, limit)
	rows, err := db.Query(`SELECT c.id,c.name,c.kind,c.latest,(SELECT count(*) FROM messages m WHERE m.conversation_id=c.id),coalesce(l.sender,''),coalesce(l.body,''),coalesce(l.notice,0) FROM conversations c LEFT JOIN messages l ON l.key=(SELECT m.key FROM messages m WHERE m.conversation_id=c.id ORDER BY m.timestamp DESC,m.key DESC LIMIT 1)`+clause+` ORDER BY c.latest DESC,c.id LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []serviceConversation{}
	for rows.Next() {
		var c serviceConversation
		var ts int64
		var sender, body string
		var notice int
		if err = rows.Scan(&c.ID, &c.Name, &c.Kind, &ts, &c.Count, &sender, &body, &notice); err != nil {
			return nil, err
		}
		if ts > 0 {
			c.Latest = time.UnixMilli(ts).Local().Format("2006-01-02 15:04:05")
		}
		if body != "" {
			if c.Kind == "群聊" && notice == 0 && sender != "" {
				body = sender + ": " + body
			}
			c.Preview = previewText(body)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func loadAssetsByMessageKeys(db *sql.DB, keys []string) (map[string][]storedAsset, error) {
	byKey := make(map[string][]storedAsset, len(keys))
	if len(keys) == 0 {
		return byKey, nil
	}
	const chunkSize = 400
	for start := 0; start < len(keys); start += chunkSize {
		end := start + chunkSize
		if end > len(keys) {
			end = len(keys)
		}
		batch := keys[start:end]
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(batch)), ",")
		args := make([]any, len(batch))
		for i, k := range batch {
			args[i] = k
		}
		rows, err := db.Query(`SELECT a.message_key,a.id,a.name,a.local_path,a.kind,coalesce(r.url,'') FROM assets a LEFT JOIN asset_remote r ON r.asset_id=a.id WHERE a.message_key IN (`+placeholders+`) ORDER BY a.id`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var msgKey, kind, remoteURL string
			var a storedAsset
			if err = rows.Scan(&msgKey, &a.ID, &a.Name, &a.Path, &kind, &remoteURL); err != nil {
				rows.Close()
				return nil, err
			}
			a.Image = kind == "image"
			a.Available = a.Path != "" || (a.Image && remoteURL != "")
			byKey[msgKey] = append(byKey[msgKey], a)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return byKey, nil
}

func attachServiceAssets(db *sql.DB, msgs []serviceMessage) error {
	if len(msgs) == 0 {
		return nil
	}
	keys := make([]string, len(msgs))
	for i := range msgs {
		keys[i] = msgs[i].Key
	}
	byKey, err := loadAssetsByMessageKeys(db, keys)
	if err != nil {
		return err
	}
	for i := range msgs {
		list := byKey[msgs[i].Key]
		if len(list) == 0 {
			continue
		}
		assets := make([]serviceAsset, len(list))
		for j, a := range list {
			assets[j] = serviceAsset{ID: a.ID, Name: a.Name, Image: a.Image, Available: a.Available}
		}
		msgs[i].Assets = assets
	}
	return nil
}

func serviceQueryMessages(db *sql.DB, f messageQuery) (messageQueryResult, error) {
	return serviceQueryMessagesAt(db, f, time.Now())
}

func serviceQueryMessagesAt(db *sql.DB, f messageQuery, now time.Time) (messageQueryResult, error) {
	out := messageQueryResult{Messages: []serviceMessage{}}
	limit := f.Limit
	if limit < 1 || limit > 200 {
		limit = 50
	}
	var where []string
	var args []any
	if f.Cursor != "" {
		b, err := base64.RawURLEncoding.DecodeString(f.Cursor)
		var c serviceCursor
		if err != nil || json.Unmarshal(b, &c) != nil || c.Key == "" || c.Timestamp <= 0 || c.AsOf <= 0 {
			return out, fmt.Errorf("无效游标")
		}
		now = time.UnixMilli(c.AsOf)
		where = append(where, "(m.timestamp,m.key)<(?,?)")
		args = append(args, c.Timestamp, c.Key)
	}
	sinceMs, err := parseTimeParam(f.Since, now)
	if err != nil {
		return out, err
	}
	untilMs, err := parseTimeParam(f.Until, now)
	if err != nil {
		return out, err
	}
	kind := normalizeKind(f.Kind)
	q := strings.TrimSpace(f.Query)

	if id := strings.TrimSpace(f.ConversationID); id != "" {
		where = append(where, "m.conversation_id=?")
		args = append(args, id)
	}
	if conv := strings.TrimSpace(f.Conversation); conv != "" {
		where = append(where, `c.name LIKE ? ESCAPE '\'`)
		args = append(args, likePattern(conv))
	}
	if kind != "" {
		where = append(where, "c.kind=?")
		args = append(args, kind)
	}
	senderID := strings.TrimSpace(f.SenderID)
	sender := strings.TrimSpace(f.Sender)
	if f.person {
		if senderID != "" {
			where = append(where, `(m.sender_id=? OR (c.kind='单聊' AND instr(':'||c.id||':',':'||?||':')>0))`)
			args = append(args, senderID, senderID)
		} else {
			where = append(where, `(m.sender LIKE ? ESCAPE '\' OR (c.kind='单聊' AND c.name LIKE ? ESCAPE '\'))`)
			pat := likePattern(sender)
			args = append(args, pat, pat)
		}
	} else {
		if senderID != "" {
			where = append(where, "m.sender_id=?")
			args = append(args, senderID)
		}
		if sender != "" {
			where = append(where, `m.sender LIKE ? ESCAPE '\'`)
			args = append(args, likePattern(sender))
		}
	}
	if sinceMs > 0 {
		where = append(where, "m.timestamp>=?")
		args = append(args, sinceMs)
	}
	if untilMs > 0 {
		where = append(where, "m.timestamp<=?")
		args = append(args, untilMs)
	}
	if !f.IncludeNotice {
		where = append(where, "coalesce(m.notice,0)=0")
	}

	useFTS := utf8.RuneCountInString(q) >= 3
	buildSQL := func(withFTS bool) (string, []any) {
		w := append([]string(nil), where...)
		a := append([]any(nil), args...)
		from := `FROM messages m JOIN conversations c ON c.id=m.conversation_id`
		if q != "" {
			if withFTS {
				from += ` JOIN messages_fts f ON f.rowid=m.rowid`
				w = append(w, `messages_fts MATCH ?`, `m.body LIKE ? ESCAPE '\'`)
				a = append(a, `"`+strings.ReplaceAll(q, `"`, `""`)+`"`, likePattern(q))
			} else {
				w = append(w, `m.body LIKE ? ESCAPE '\'`)
				a = append(a, likePattern(q))
			}
		}
		clause := ""
		if len(w) > 0 {
			clause = " WHERE " + strings.Join(w, " AND ")
		}
		a = append(a, limit+1)
		sqlStr := serviceMessageSelect + from + clause + ` ORDER BY m.timestamp DESC,m.key DESC LIMIT ?`
		return sqlStr, a
	}

	sqlStr, qArgs := buildSQL(useFTS)
	rows, err := db.Query(sqlStr, qArgs...)
	if err != nil && useFTS {
		sqlStr, qArgs = buildSQL(false)
		rows, err = db.Query(sqlStr, qArgs...)
	}
	if err != nil {
		return out, err
	}
	for rows.Next() {
		m, err := scanServiceMessage(rows)
		if err != nil {
			rows.Close()
			return out, err
		}
		out.Messages = append(out.Messages, m)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return out, err
	}
	if len(out.Messages) > limit {
		out.HasMore = true
		out.Messages = out.Messages[:limit]
		last := out.Messages[limit-1]
		b, _ := json.Marshal(serviceCursor{pageCursor{Timestamp: last.Timestamp, Key: last.Key}, now.UnixMilli()})
		out.NextCursor = base64.RawURLEncoding.EncodeToString(b)
	}
	if err := attachServiceAssets(db, out.Messages); err != nil {
		return out, err
	}
	if strings.EqualFold(strings.TrimSpace(f.Order), "asc") {
		for i, j := 0, len(out.Messages)-1; i < j; i, j = i+1, j-1 {
			out.Messages[i], out.Messages[j] = out.Messages[j], out.Messages[i]
		}
	}
	out.Count = len(out.Messages)
	return out, nil
}

type recentQuery struct {
	Name           string `json:"name"`
	SenderID       string `json:"sender_id"`
	Scope          string `json:"scope"`
	ConversationID string `json:"conversation_id"`
	Sender         string `json:"sender"`
	Since          string `json:"since"`
	Until          string `json:"until"`
	Query          string `json:"q"`
	Order          string `json:"order"`
	Limit          int    `json:"limit"`
	Cursor         string `json:"cursor"`
}

func recentParams(q url.Values) recentQuery {
	limit, _ := strconv.Atoi(q.Get("limit"))
	return recentQuery{
		Name: q.Get("name"), SenderID: q.Get("sender_id"), Scope: q.Get("scope"),
		ConversationID: q.Get("conversation_id"), Sender: q.Get("sender"),
		Since: q.Get("since"), Until: q.Get("until"), Query: q.Get("q"), Order: q.Get("order"), Limit: limit, Cursor: q.Get("cursor"),
	}
}

func (q recentQuery) filter() messageQuery {
	if strings.EqualFold(strings.TrimSpace(q.Since), "all") {
		q.Since = ""
	}
	return messageQuery{Query: q.Query, Since: q.Since, Until: q.Until, Limit: q.Limit, Order: q.Order, Cursor: q.Cursor}
}

func servicePersonRecent(db *sql.DB, q recentQuery) (messageQueryResult, error) {
	f := q.filter()
	f.SenderID = strings.TrimSpace(q.SenderID)
	if strings.Contains(f.SenderID, ":") {
		return messageQueryResult{}, fmt.Errorf("无效的 sender_id")
	}
	if f.SenderID == "" {
		f.Sender = strings.TrimSpace(q.Name)
		if f.Sender == "" {
			return messageQueryResult{}, fmt.Errorf("请提供人名 name 或 sender_id")
		}
	}
	switch strings.ToLower(strings.TrimSpace(q.Scope)) {
	case "direct", "single", "单聊":
		f.Kind = "单聊"
		if f.SenderID == "" {
			f.Conversation, f.Sender = f.Sender, ""
		} else {
			f.person = true
		}
	case "group", "群聊":
		f.Kind = "群聊"
	default:
		f.person = true
	}
	return serviceQueryMessages(db, f)
}

func serviceGroupRecent(db *sql.DB, q recentQuery) (messageQueryResult, error) {
	if strings.TrimSpace(q.Name) == "" && strings.TrimSpace(q.ConversationID) == "" {
		return messageQueryResult{}, fmt.Errorf("请提供群名称 name 或 conversation_id")
	}
	f := q.filter()
	f.ConversationID = q.ConversationID
	f.Conversation = q.Name
	f.Kind = "群聊"
	f.Sender = q.Sender
	return serviceQueryMessages(db, f)
}

func serviceAuthorized(r *http.Request, token string) bool {
	if token == "" {
		return true
	}
	got := strings.TrimSpace(r.Header.Get("X-API-Key"))
	if got == "" {
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
			got = strings.TrimSpace(auth[7:])
		}
	}
	if got == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1
}

type serviceParamSpec struct {
	Name     string   `json:"name"`
	Type     string   `json:"type"`
	Required bool     `json:"required,omitempty"`
	Default  string   `json:"default,omitempty"`
	Enum     []string `json:"enum,omitempty"`
	Example  string   `json:"example,omitempty"`
	Desc     string   `json:"desc"`
}

type serviceEndpointSpec struct {
	Method string             `json:"method"`
	Path   string             `json:"path"`
	Desc   string             `json:"desc"`
	Params []serviceParamSpec `json:"params,omitempty"`
}

const serviceCursorDesc = "传入上页的 next_cursor 查询更早的消息，保持筛选条件不变。order 只影响页内排序。"

func serviceEndpointSpecs() []serviceEndpointSpec {
	return []serviceEndpointSpec{
		{Method: "GET", Path: "/api/v1/health", Desc: "服务健康与本地库统计"},
		{Method: "GET", Path: "/api/v1/schema", Desc: "获取全部 RESTful 端点参数规范与 MCP Tools 定义"},
		{
			Method: "GET", Path: "/api/v1/conversations", Desc: "查询会话列表（群聊/单聊）",
			Params: []serviceParamSpec{
				{Name: "kind", Type: "string", Default: "all", Enum: []string{"all", "group", "direct"}, Desc: "会话类型过滤"},
				{Name: "q", Type: "string", Example: "研发", Desc: "按会话名称模糊匹配"},
				{Name: "limit", Type: "int", Default: "50", Example: "20", Desc: "返回上限（1–200）"},
			},
		},
		{
			Method: "GET", Path: "/api/v1/messages", Desc: "多条件过滤查询聊天记录",
			Params: []serviceParamSpec{
				{Name: "conversation_id", Type: "string", Desc: "精确会话 ID"},
				{Name: "conversation", Type: "string", Example: "研发群", Desc: "会话名模糊匹配"},
				{Name: "kind", Type: "string", Enum: []string{"all", "group", "direct"}, Desc: "会话类型"},
				{Name: "sender", Type: "string", Example: "张三", Desc: "发送人姓名/昵称模糊匹配"},
				{Name: "sender_id", Type: "string", Desc: "精确发送人 UID"},
				{Name: "q", Type: "string", Example: "进度", Desc: "正文关键词（≥3 字符走 FTS5 索引）"},
				{Name: "since", Type: "string", Example: "7d", Desc: "起始时间：30m/24h/7d/2w、YYYY-MM-DD、RFC3339 或时间戳"},
				{Name: "until", Type: "string", Desc: "截止时间，格式同 since"},
				{Name: "include_notice", Type: "bool", Default: "false", Desc: "是否包含系统通知（1/true）"},
				{Name: "limit", Type: "int", Default: "50", Desc: "返回条数上限（1–200）"},
				{Name: "cursor", Type: "string", Desc: serviceCursorDesc},
				{Name: "order", Type: "string", Default: "desc", Enum: []string{"desc", "asc"}, Desc: "desc 最新在前，asc 时间正序"},
			},
		},
		{
			Method: "GET", Path: "/api/v1/person/recent", Desc: "获取某人近期聊天信息",
			Params: []serviceParamSpec{
				{Name: "name", Type: "string", Example: "张三", Desc: "联系人姓名/昵称（与 sender_id 至少填一个）"},
				{Name: "sender_id", Type: "string", Desc: "精确联系人 UID，优先于 name，单聊包含双方消息"},
				{Name: "scope", Type: "string", Default: "all", Enum: []string{"all", "direct", "group"}, Desc: "all 单聊+群发言，direct 仅单聊，group 仅群发言"},
				{Name: "since", Type: "string", Example: "30d", Desc: "起始时间（留空不限时间，按最新返回）"},
				{Name: "until", Type: "string", Desc: "截止时间（可选）"},
				{Name: "q", Type: "string", Example: "进度", Desc: "正文关键词（可选）"},
				{Name: "limit", Type: "int", Default: "50", Desc: "返回条数上限（1–200）"},
				{Name: "cursor", Type: "string", Desc: serviceCursorDesc},
				{Name: "order", Type: "string", Default: "desc", Enum: []string{"desc", "asc"}, Desc: "排序方向"},
			},
		},
		{
			Method: "GET", Path: "/api/v1/group/recent", Desc: "获取群组近期聊天信息",
			Params: []serviceParamSpec{
				{Name: "name", Type: "string", Example: "项目群", Desc: "群名称模糊匹配（与 conversation_id 至少填一个）"},
				{Name: "conversation_id", Type: "string", Desc: "精确群会话 ID（可选）"},
				{Name: "sender", Type: "string", Example: "张三", Desc: "按群内某位发送人过滤（可选）"},
				{Name: "since", Type: "string", Example: "7d", Desc: "起始时间（留空不限时间，按最新返回）"},
				{Name: "until", Type: "string", Desc: "截止时间（可选）"},
				{Name: "q", Type: "string", Example: "发版", Desc: "正文关键词（可选）"},
				{Name: "limit", Type: "int", Default: "50", Desc: "返回条数上限（1–200）"},
				{Name: "cursor", Type: "string", Desc: serviceCursorDesc},
				{Name: "order", Type: "string", Default: "desc", Enum: []string{"desc", "asc"}, Desc: "排序方向"},
			},
		},
		{
			Method: "POST", Path: "/mcp", Desc: "MCP Streamable HTTP (JSON-RPC 2.0)",
			Params: []serviceParamSpec{
				{Name: "method", Type: "string", Required: true, Enum: []string{"initialize", "ping", "tools/list", "tools/call"}, Desc: "JSON-RPC 方法名"},
				{Name: "params", Type: "object", Desc: "tools/call 时传 {name, arguments}，参数规范可通过 tools/list 获取"},
			},
		},
	}
}

// registerWorkerServiceRoutes 将 RESTful 与 MCP HTTP 接口挂载到常驻后台进程（127.0.0.1:47639）。
func registerWorkerServiceRoutes(mux *http.ServeMux, db *sql.DB, token string) {
	guard := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			host, _, err := net.SplitHostPort(r.Host)
			if err != nil || (host != "127.0.0.1" && host != "localhost") {
				http.Error(w, "invalid host", http.StatusForbidden)
				return
			}
			if !serviceAuthorized(r, token) {
				w.Header().Set("WWW-Authenticate", `Bearer realm="DingKB"`)
				http.Error(w, "未授权：请提供 Authorization: Bearer <token> 或 X-API-Key", http.StatusUnauthorized)
				return
			}
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Cache-Control", "no-store")
			next(w, r)
		}
	}

	mux.HandleFunc("/api/v1/schema", guard(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{
			"service":   "dingkb",
			"auth":      "Authorization: Bearer <token> 或 X-API-Key: <token>",
			"endpoints": serviceEndpointSpecs(),
			"mcp_tools": mcpToolDefinitions(),
		})
	}))

	mux.HandleFunc("/api/v1/health", guard(func(w http.ResponseWriter, r *http.Request) {
		var convCount, msgCount int
		_ = db.QueryRow(`SELECT count(*) FROM conversations`).Scan(&convCount)
		_ = db.QueryRow(`SELECT count(*) FROM messages`).Scan(&msgCount)
		writeJSON(w, map[string]any{
			"ok":            true,
			"service":       "dingkb",
			"conversations": convCount,
			"messages":      msgCount,
			"time":          time.Now().Format(time.RFC3339),
		})
	}))

	mux.HandleFunc("/api/v1/conversations", guard(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		limit, _ := strconv.Atoi(q.Get("limit"))
		items, err := serviceListConversations(db, q.Get("kind"), q.Get("q"), limit)
		if err != nil {
			http.Error(w, "查询会话失败: "+err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"conversations": items, "count": len(items)})
	}))

	mux.HandleFunc("/api/v1/messages", guard(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		limit, _ := strconv.Atoi(q.Get("limit"))
		res, err := serviceQueryMessages(db, messageQuery{
			ConversationID: q.Get("conversation_id"),
			Conversation:   q.Get("conversation"),
			Kind:           q.Get("kind"),
			Sender:         q.Get("sender"),
			SenderID:       q.Get("sender_id"),
			Query:          q.Get("q"),
			Since:          q.Get("since"),
			Until:          q.Get("until"),
			IncludeNotice:  q.Get("include_notice") == "1" || q.Get("include_notice") == "true",
			Limit:          limit,
			Order:          q.Get("order"),
			Cursor:         q.Get("cursor"),
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, res)
	}))

	mux.HandleFunc("/api/v1/person/recent", guard(func(w http.ResponseWriter, r *http.Request) {
		res, err := servicePersonRecent(db, recentParams(r.URL.Query()))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, res)
	}))

	mux.HandleFunc("/api/v1/group/recent", guard(func(w http.ResponseWriter, r *http.Request) {
		res, err := serviceGroupRecent(db, recentParams(r.URL.Query()))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, res)
	}))

	mux.HandleFunc("/mcp", guard(func(w http.ResponseWriter, r *http.Request) {
		handleMCPHTTP(w, r, db)
	}))
}

// registerWebServiceAdminRoutes 仅供 Web 管理面板查看后台开放服务信息及在线调试代理。
func registerWebServiceAdminRoutes(mux *http.ServeMux, db *sql.DB, token string) {
	mux.HandleFunc("/api/admin/service", func(w http.ResponseWriter, r *http.Request) {
		var convCount, msgCount int
		_ = db.QueryRow(`SELECT count(*) FROM conversations`).Scan(&convCount)
		_ = db.QueryRow(`SELECT count(*) FROM messages`).Scan(&msgCount)
		st, _ := getStatus()
		base := "http://" + address
		writeJSON(w, map[string]any{
			"running":       st.Running,
			"base_url":      base,
			"rest_base":     base + "/api/v1",
			"schema_url":    base + "/api/v1/schema",
			"mcp_url":       base + "/mcp",
			"mcp_stdio_cmd": "dingkb mcp",
			"token":         token,
			"conversations": convCount,
			"messages":      msgCount,
			"endpoints":     serviceEndpointSpecs(),
			"mcp_tools":     mcpToolDefinitions(),
		})
	})

	mux.HandleFunc("/api/admin/service/call", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Method string          `json:"method"`
			Path   string          `json:"path"`
			Body   json.RawMessage `json:"body,omitempty"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		method := strings.ToUpper(strings.TrimSpace(in.Method))
		if method != "GET" && method != "POST" {
			http.Error(w, "不支持的请求方法", http.StatusBadRequest)
			return
		}
		if !strings.HasPrefix(in.Path, "/api/v1/") && in.Path != "/mcp" {
			http.Error(w, "仅允许调试 /api/v1/* 与 /mcp", http.StatusBadRequest)
			return
		}
		var reqBody io.Reader
		if method == "POST" && len(in.Body) > 0 {
			reqBody = bytes.NewReader(in.Body)
		}
		req, err := http.NewRequest(method, "http://"+address+in.Path, reqBody)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if method == "POST" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
		if err != nil {
			http.Error(w, "后台常驻服务未运行，请先启动后台（dingkb start 或在“后台管理”点击启动后台）", http.StatusServiceUnavailable)
			return
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if err != nil {
			http.Error(w, "读取后台响应失败: "+err.Error(), http.StatusBadGateway)
			return
		}
		if ct := resp.Header.Get("Content-Type"); ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(b)
	})
}
