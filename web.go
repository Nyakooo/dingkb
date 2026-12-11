package main

import (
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
type messagePage struct {
	Messages []storedMessage `json:"messages"`
	Next     string          `json:"next"`
	SelfUID  string          `json:"self_uid,omitempty"`
}

func sqlConversations(db *sql.DB, uid, q string) ([]webConversation, error) {
	q = strings.TrimSpace(q)
	pattern := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q) + "%"
	baseSelect := `SELECT c.id,c.name,c.kind,c.latest,(SELECT count(*) FROM messages m WHERE m.conversation_id=c.id),coalesce(l.sender,''),coalesce(l.body,''),coalesce(l.notice,0) FROM conversations c LEFT JOIN messages l ON l.key=(SELECT m.key FROM messages m WHERE m.conversation_id=c.id ORDER BY m.timestamp DESC,m.key DESC LIMIT 1)`
	query := baseSelect + ` ORDER BY c.latest DESC,c.id`
	var args []any
	if q != "" {
		senderCond := `m.sender LIKE ? ESCAPE '\'`
		if uid != "" {
			senderCond = `(m.sender LIKE ? ESCAPE '\' AND (c.kind='群聊' OR m.sender_id<>?))`
		}
		rankExpr := `CASE WHEN c.name LIKE ? ESCAPE '\' THEN 0 WHEN EXISTS(SELECT 1 FROM messages m WHERE m.conversation_id=c.id AND ` + senderCond + `) THEN 1 ELSE 2 END`
		if utf8.RuneCountInString(q) >= 3 {
			ftsTerm := `"` + strings.ReplaceAll(q, `"`, `""`) + `"`
			query = baseSelect + ` WHERE c.name LIKE ? ESCAPE '\' OR EXISTS(SELECT 1 FROM messages m WHERE m.conversation_id=c.id AND ` + senderCond + `) OR c.id IN (SELECT m.conversation_id FROM messages m JOIN messages_fts f ON f.rowid=m.rowid WHERE messages_fts MATCH ? AND m.body LIKE ? ESCAPE '\') ORDER BY ` + rankExpr + `,c.latest DESC,c.id`
			if uid != "" {
				args = []any{pattern, pattern, uid, ftsTerm, pattern, pattern, pattern, uid}
			} else {
				args = []any{pattern, pattern, ftsTerm, pattern, pattern, pattern}
			}
		} else {
			query = baseSelect + ` WHERE c.name LIKE ? ESCAPE '\' OR EXISTS(SELECT 1 FROM messages m WHERE m.conversation_id=c.id AND (` + senderCond + ` OR m.body LIKE ? ESCAPE '\')) ORDER BY ` + rankExpr + `,c.latest DESC,c.id`
			if uid != "" {
				args = []any{pattern, pattern, uid, pattern, pattern, pattern, uid}
			} else {
				args = []any{pattern, pattern, pattern, pattern, pattern}
			}
		}
	}
	rows, e := db.Query(query, args...)
	if e != nil && utf8.RuneCountInString(q) >= 3 {
		// 特殊字符可能导致 FTS 语法错误，回退到 LIKE。
		senderCond := `m.sender LIKE ? ESCAPE '\'`
		if uid != "" {
			senderCond = `(m.sender LIKE ? ESCAPE '\' AND (c.kind='群聊' OR m.sender_id<>?))`
		}
		rankExpr := `CASE WHEN c.name LIKE ? ESCAPE '\' THEN 0 WHEN EXISTS(SELECT 1 FROM messages m WHERE m.conversation_id=c.id AND ` + senderCond + `) THEN 1 ELSE 2 END`
		query = baseSelect + ` WHERE c.name LIKE ? ESCAPE '\' OR EXISTS(SELECT 1 FROM messages m WHERE m.conversation_id=c.id AND (` + senderCond + ` OR m.body LIKE ? ESCAPE '\')) ORDER BY ` + rankExpr + `,c.latest DESC,c.id`
		if uid != "" {
			rows, e = db.Query(query, pattern, pattern, uid, pattern, pattern, pattern, uid)
		} else {
			rows, e = db.Query(query, pattern, pattern, pattern, pattern, pattern)
		}
	}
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
	for i := range out {
		key := ""
		if out[i].Kind == "群聊" {
			key = "g:" + out[i].ID
		} else if parts := strings.Split(out[i].ID, ":"); len(parts) == 2 {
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
			out[i].AvatarID = key
		}
	}
	return out, nil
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
	args := []any{id}
	where := ""
	if around != "" {
		var ts int64
		var key string
		if e := db.QueryRow(`SELECT timestamp,key FROM messages WHERE conversation_id=? AND key=?`, id, around).Scan(&ts, &key); e != nil {
			return out, fmt.Errorf("未找到定位消息")
		}
		where = " AND (timestamp,key)<=(?,?)"
		args = append(args, ts, key)
	} else if after != "" {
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
	rows, e := db.Query(`SELECT key,conversation_id,sender,sender_id,timestamp,body,coalesce(content_type,0),coalesce(reactions,''),coalesce(notice,0),coalesce(reply_to,''),CASE WHEN content_type IN (102,1500) THEN coalesce((SELECT raw_content FROM message_source WHERE message_key=messages.key),'') ELSE '' END FROM messages WHERE conversation_id=?`+where+` ORDER BY timestamp DESC,key DESC LIMIT ?`, args...)
	if e != nil {
		return out, e
	}
	for rows.Next() {
		var m storedMessage
		var reactions, rawForward string
		var notice int
		if e = rows.Scan(&m.Key, &m.Conversation, &m.Sender, &m.SenderID, &m.Timestamp, &m.Body, &m.ContentType, &reactions, &notice, &m.ReplyTo, &rawForward); e != nil {
			rows.Close()
			return out, e
		}
		m.Notice = notice != 0
		if rawForward != "" && m.ContentType == 1500 {
			record := forwardedPreview(forwardedAttachments(rawForward), m.Body)
			m.Body, m.ForwardedSummary = record.Title, record.Summary
		}
		if rawForward != "" && m.ContentType == 102 {
			m.LinkTitle, m.LinkURL = shareLinkDetails(rawForward)
		}
		if reactions != "" {
			_ = json.Unmarshal([]byte(reactions), &m.Reactions)
		}
		m.Assets = []storedAsset{}
		out.Messages = append(out.Messages, m)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return out, e
	}
	if len(out.Messages) > limit {
		out.Messages = out.Messages[:limit]
		last := out.Messages[len(out.Messages)-1]
		b, _ := json.Marshal(pageCursor{last.Timestamp, last.Key})
		out.Next = base64.RawURLEncoding.EncodeToString(b)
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
			if e := db.QueryRow(`SELECT coalesce((SELECT local_path FROM thumbnails WHERE asset_id=assets.id),local_path), kind, '' FROM assets WHERE id=?`, id).Scan(&p, &kind, &remoteURL); e != nil {
				http.NotFound(w, r)
				return
			}
		} else {
			if e := db.QueryRow(`SELECT a.local_path, a.kind, coalesce(r.url,'') FROM assets a LEFT JOIN asset_remote r ON r.asset_id=a.id WHERE a.id=?`, id).Scan(&p, &kind, &remoteURL); e != nil {
				http.NotFound(w, r)
				return
			}
		}
		if full && kind == "image" && remoteURL != "" && isSmallLocalImage(root, p) {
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
