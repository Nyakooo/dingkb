package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
)

type storedAsset struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Path      string `json:"-"`
	Source    string `json:"-"`
	Available bool   `json:"available"`
	Image     bool   `json:"image"`
}
type storedReaction struct {
	Name  string   `json:"name"`
	Count int      `json:"count"`
	Type  int      `json:"type,omitempty"`
	Users []string `json:"users,omitempty"`
}
type storedMessage struct {
	Key              string           `json:"key"`
	Conversation     string           `json:"conversation_id"`
	Sender           string           `json:"sender"`
	SenderID         string           `json:"sender_id"`
	Timestamp        int64            `json:"timestamp"`
	Body             string           `json:"body"`
	ForwardedSummary string           `json:"forwarded_summary,omitempty"`
	LinkURL          string           `json:"link_url,omitempty"`
	LinkTitle        string           `json:"link_title,omitempty"`
	ContentType      int              `json:"content_type,omitempty"`
	Notice           bool             `json:"notice,omitempty"`
	Edited           bool             `json:"edited,omitempty"`
	ReplyTo          string           `json:"reply_to,omitempty"`
	Reactions        []storedReaction `json:"reactions,omitempty"`
	Assets           []storedAsset    `json:"assets"`
}

func openStore(root string) (*sql.DB, error) {
	if e := os.MkdirAll(root, 0700); e != nil {
		return nil, e
	}
	u := url.URL{Scheme: "file", Opaque: filepath.ToSlash(filepath.Join(root, "dingkb.db"))}
	db, e := sql.Open("sqlite", u.String())
	if e != nil {
		return nil, e
	}
	db.SetMaxOpenConns(1)
	for _, q := range []string{`PRAGMA busy_timeout=5000`, `PRAGMA journal_mode=WAL`, `PRAGMA synchronous=NORMAL`, `PRAGMA foreign_keys=ON`, `CREATE TABLE IF NOT EXISTS conversations(id TEXT PRIMARY KEY, name TEXT NOT NULL, kind TEXT NOT NULL, latest INTEGER NOT NULL DEFAULT 0)`, `CREATE TABLE IF NOT EXISTS messages(key TEXT PRIMARY KEY, conversation_id TEXT NOT NULL, sender TEXT NOT NULL, sender_id TEXT NOT NULL DEFAULT '', timestamp INTEGER NOT NULL, body TEXT NOT NULL, content_type INTEGER NOT NULL DEFAULT 0, reactions TEXT NOT NULL DEFAULT '', notice INTEGER NOT NULL DEFAULT 0, FOREIGN KEY(conversation_id) REFERENCES conversations(id))`, `CREATE INDEX IF NOT EXISTS messages_page ON messages(conversation_id,timestamp DESC,key DESC)`, `CREATE INDEX IF NOT EXISTS messages_time ON messages(timestamp DESC,key DESC)`, `CREATE INDEX IF NOT EXISTS messages_sender_time ON messages(sender_id,timestamp DESC,key DESC)`, `CREATE INDEX IF NOT EXISTS messages_sender ON messages(sender,timestamp DESC)`, `CREATE TABLE IF NOT EXISTS message_source(message_key TEXT PRIMARY KEY,raw_content TEXT NOT NULL,raw_attachments TEXT NOT NULL,FOREIGN KEY(message_key) REFERENCES messages(key))`, `CREATE TABLE IF NOT EXISTS assets(id TEXT PRIMARY KEY,message_key TEXT NOT NULL,name TEXT NOT NULL,source TEXT NOT NULL DEFAULT '',local_path TEXT NOT NULL DEFAULT '',kind TEXT NOT NULL DEFAULT '',FOREIGN KEY(message_key) REFERENCES messages(key))`, `CREATE INDEX IF NOT EXISTS assets_message ON assets(message_key)`, `CREATE TABLE IF NOT EXISTS metadata(key TEXT PRIMARY KEY,value TEXT NOT NULL)`, `CREATE TABLE IF NOT EXISTS avatars(uid TEXT PRIMARY KEY,local_path TEXT NOT NULL)`} {
		if _, e = db.Exec(q); e != nil {
			db.Close()
			return nil, e
		}
	}
	if _, e = db.Exec(`CREATE TABLE IF NOT EXISTS thumbnails(asset_id TEXT PRIMARY KEY,local_path TEXT NOT NULL,FOREIGN KEY(asset_id) REFERENCES assets(id))`); e != nil {
		db.Close()
		return nil, e
	}
	if _, e = db.Exec(`CREATE TABLE IF NOT EXISTS card_cache(card_id TEXT PRIMARY KEY, raw TEXT NOT NULL, modified INTEGER NOT NULL DEFAULT 0, complete INTEGER NOT NULL DEFAULT 0)`); e != nil {
		db.Close()
		return nil, e
	}
	if e = ensureColumn(db, "card_cache", "complete_raw", `complete_raw TEXT NOT NULL DEFAULT ''`); e != nil {
		db.Close()
		return nil, e
	}
	if _, e = db.Exec(`CREATE TABLE IF NOT EXISTS asset_remote(asset_id TEXT PRIMARY KEY,url TEXT NOT NULL,last_attempt INTEGER NOT NULL DEFAULT 0,FOREIGN KEY(asset_id) REFERENCES assets(id))`); e != nil {
		db.Close()
		return nil, e
	}
	if e = ensureColumn(db, "messages", "reactions", `reactions TEXT NOT NULL DEFAULT ''`); e != nil {
		db.Close()
		return nil, e
	}
	if e = ensureColumn(db, "messages", "notice", `notice INTEGER NOT NULL DEFAULT 0`); e != nil {
		db.Close()
		return nil, e
	}
	if e = ensureColumn(db, "messages", "edited", "edited INTEGER NOT NULL DEFAULT 0"); e != nil {
		db.Close()
		return nil, e
	}
	if e = ensureColumn(db, "messages", "reply_to", `reply_to TEXT NOT NULL DEFAULT ''`); e != nil {
		db.Close()
		return nil, e
	}
	if e = ensureColumn(db, "messages", "mid", `mid TEXT NOT NULL DEFAULT ''`); e != nil {
		db.Close()
		return nil, e
	}
	if _, e = db.Exec(`CREATE INDEX IF NOT EXISTS messages_cid_mid ON messages(conversation_id,mid)`); e != nil {
		db.Close()
		return nil, e
	}
	if e = ensureColumn(db, "assets", "opt_status", `opt_status TEXT NOT NULL DEFAULT ''`); e != nil {
		db.Close()
		return nil, e
	}
	if e = ensureColumn(db, "assets", "opt_saved", `opt_saved INTEGER NOT NULL DEFAULT 0`); e != nil {
		db.Close()
		return nil, e
	}
	if e = ensureColumn(db, "thumbnails", "opt_status", `opt_status TEXT NOT NULL DEFAULT ''`); e != nil {
		db.Close()
		return nil, e
	}
	if e = ensureColumn(db, "thumbnails", "opt_saved", `opt_saved INTEGER NOT NULL DEFAULT 0`); e != nil {
		db.Close()
		return nil, e
	}
	if e = ensureColumn(db, "avatars", "opt_status", `opt_status TEXT NOT NULL DEFAULT ''`); e != nil {
		db.Close()
		return nil, e
	}
	if e = ensureColumn(db, "avatars", "opt_saved", `opt_saved INTEGER NOT NULL DEFAULT 0`); e != nil {
		db.Close()
		return nil, e
	}
	tx, e := db.Begin()
	if e != nil {
		db.Close()
		return nil, e
	}
	for _, q := range []string{
		`CREATE VIRTUAL TABLE IF NOT EXISTS messages_fts USING fts5(body, content='messages', content_rowid='rowid', tokenize='trigram')`,
		`CREATE TRIGGER IF NOT EXISTS messages_fts_insert AFTER INSERT ON messages BEGIN INSERT INTO messages_fts(rowid,body) VALUES(new.rowid,new.body); END`,
		`CREATE TRIGGER IF NOT EXISTS messages_fts_delete AFTER DELETE ON messages BEGIN INSERT INTO messages_fts(messages_fts,rowid,body) VALUES('delete',old.rowid,old.body); END`,
		`CREATE TRIGGER IF NOT EXISTS messages_fts_update AFTER UPDATE OF body ON messages BEGIN INSERT INTO messages_fts(messages_fts,rowid,body) VALUES('delete',old.rowid,old.body); INSERT INTO messages_fts(rowid,body) VALUES(new.rowid,new.body); END`,
	} {
		if _, e = tx.Exec(q); e != nil {
			tx.Rollback()
			db.Close()
			return nil, e
		}
	}
	var marker string
	e = tx.QueryRow(`SELECT value FROM metadata WHERE key='fts_initialized'`).Scan(&marker)
	if e == sql.ErrNoRows {
		if _, e = tx.Exec(`INSERT INTO messages_fts(messages_fts) VALUES('rebuild')`); e == nil {
			_, e = tx.Exec(`INSERT INTO metadata(key,value) VALUES('fts_initialized','1')`)
		}
	}
	if e != nil {
		tx.Rollback()
		db.Close()
		return nil, e
	}
	if e = tx.Commit(); e != nil {
		db.Close()
		return nil, e
	}
	return db, nil
}

// openReadOnlyStore 打开只读多连接池，供常驻后台的 Web 浏览与 RESTful/MCP 并发查询使用。
func openReadOnlyStore(root string) (*sql.DB, error) {
	initDB, err := openStore(root)
	if err != nil {
		return nil, err
	}
	initDB.Close()

	u := url.URL{Scheme: "file", Opaque: filepath.ToSlash(filepath.Join(root, "dingkb.db"))}
	db, err := sql.Open("sqlite", u.String()+"?mode=ro")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	if _, err = db.Exec(`PRAGMA busy_timeout=5000`); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}
func ensureColumn(db *sql.DB, table, column, ddl string) error {
	rows, e := db.Query(fmt.Sprintf(`PRAGMA table_info("%s")`, table))
	if e != nil {
		return e
	}
	found := false
	for rows.Next() {
		var cid, notnull, pk int
		var name, kind string
		var dflt any
		if e = rows.Scan(&cid, &name, &kind, &notnull, &dflt, &pk); e != nil {
			rows.Close()
			return e
		}
		if name == column {
			found = true
		}
	}
	e = rows.Err()
	rows.Close()
	if e != nil || found {
		return e
	}
	_, e = db.Exec(fmt.Sprintf(`ALTER TABLE "%s" ADD COLUMN %s`, table, ddl))
	return e
}
func addConversation(tx *sql.Tx, id, name, kind string, ts int64) error {
	_, e := tx.Exec(`INSERT INTO conversations(id,name,kind,latest) VALUES(?,?,?,?) ON CONFLICT(id) DO UPDATE SET name=CASE WHEN excluded.name<>'' THEN excluded.name ELSE name END,kind=excluded.kind,latest=max(latest,excluded.latest)`, id, name, kind, ts)
	return e
}
func copyResource(src, dest string) error {
	_, err := copyResourceReplace(src, dest, false)
	return err
}

func copyResourceReplace(src, dest string, replaceLarger bool) (bool, error) {
	if !filepath.IsAbs(src) || strings.HasPrefix(src, `\\`) {
		return false, errors.New("非本地资源")
	}
	in, e := os.Open(src)
	if e != nil {
		return false, e
	}
	defer in.Close()
	info, e := in.Stat()
	if e != nil {
		return false, e
	}
	if !info.Mode().IsRegular() {
		return false, errors.New("资源不是普通文件")
	}
	if e = os.MkdirAll(filepath.Dir(dest), 0700); e != nil {
		return false, e
	}
	upgraded := false
	if destInfo, e := os.Stat(dest); e == nil {
		if !replaceLarger || info.Size() <= destInfo.Size() {
			return false, nil
		}
		upgraded = true
	} else if !os.IsNotExist(e) {
		return false, e
	}
	out, e := os.CreateTemp(filepath.Dir(dest), ".resource-*")
	if e != nil {
		return false, e
	}
	name := out.Name()
	defer os.Remove(name)
	if _, e = io.Copy(out, in); e != nil {
		out.Close()
		return false, e
	}
	if e = out.Sync(); e != nil {
		out.Close()
		return false, e
	}
	if e = out.Close(); e != nil {
		return false, e
	}
	if e = os.Rename(name, dest); e != nil {
		return false, e
	}
	return upgraded, nil
}
func cacheCandidates(base string) map[string][]string {
	found := map[string][]string{}
	for _, root := range []string{filepath.Join(base, "ImageFiles"), filepath.Join(base, "AudioFiles"), filepath.Join(base, "VideoFiles"), filepath.Join(base, "resource_cache"), filepath.Join(filepath.Dir(base), "globalStorage", "resource_cache")} {
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, e error) error {
			if e != nil {
				return nil
			}
			if !d.IsDir() && d.Type().IsRegular() {
				k := strings.ToLower(d.Name())
				found[k] = append(found[k], p)
			}
			return nil
		})
	}
	return found
}
func loadKnownSenderNames(db *sql.DB) map[string]string {
	out := map[string]string{}
	rows, err := db.Query(`SELECT sender_id, sender FROM messages WHERE sender_id<>'' AND sender<>'' GROUP BY sender_id`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		if rows.Scan(&id, &name) == nil && id != "" && name != "" && name != id && name != "未知发送人" {
			out[id] = name
		}
	}
	return out
}

func findBackfillConversations(ctx context.Context, db *sql.DB, s *chatStore, sinceTs int64) ([]string, error) {
	if sinceTs <= 0 {
		return nil, nil
	}
	type convRange struct {
		count int
		minTS int64
	}
	local := map[string]convRange{}
	rows, err := db.QueryContext(ctx, `SELECT conversation_id, COUNT(*), coalesce(MIN(timestamp),0) FROM messages WHERE timestamp<? GROUP BY conversation_id`, sinceTs)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var cid string
		var r convRange
		if err = rows.Scan(&cid, &r.count, &r.minTS); err != nil {
			rows.Close()
			return nil, err
		}
		local[cid] = r
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	parts := make([]string, 0, len(s.tables))
	args := make([]any, 0, len(s.tables))
	for _, t := range s.tables {
		parts = append(parts, fmt.Sprintf(`SELECT cid, createdAt FROM "%s" WHERE coalesce(recallStatus,0)=0 AND coalesce(createdAt,0)>0 AND coalesce(createdAt,0)<? AND coalesce(cid,'')<>''`, t))
		args = append(args, sinceTs)
	}
	srcRows, err := s.db.QueryContext(ctx, `SELECT cid, COUNT(*), MIN(createdAt) FROM (`+strings.Join(parts, " UNION ALL ")+`) GROUP BY cid`, args...)
	if err != nil {
		return nil, err
	}
	defer srcRows.Close()
	var cids []string
	for srcRows.Next() {
		var cid string
		var srcCount int
		var srcMinTS int64
		if err = srcRows.Scan(&cid, &srcCount, &srcMinTS); err != nil {
			return nil, err
		}
		loc, ok := local[cid]
		if !ok || srcCount > loc.count || (srcMinTS > 0 && (loc.minTS == 0 || srcMinTS < loc.minTS)) {
			cids = append(cids, cid)
		}
	}
	return cids, srcRows.Err()
}

func syncSQLite(ctx context.Context, c config, s *chatStore, progress func(string, int, int)) (int, error) {
	db, e := openStore(c.Root)
	if e != nil {
		return 0, e
	}
	defer db.Close()
	if progress != nil {
		progress("读取并解析聊天记录", 0, 0)
	}
	var candidates map[string][]string
	getCandidates := func() map[string][]string {
		if candidates == nil {
			if progress != nil {
				progress("扫描本机资源缓存", 0, 0)
			}
			candidates = cacheCandidates(c.DataDir)
		}
		return candidates
	}

	cal := loadCalendarEvents(c)
	count := 0
	cards, e := loadCachedCards(db)
	if e != nil {
		return 0, e
	}
	prepare := func(conversations map[string]chatConversation, items []item) error {
		if err := refreshConversationNames(ctx, db, conversations); err != nil {
			return err
		}
		if progress != nil {
			progress("读取已加载的钉钉卡片", 0, 0)
		}
		for id, card := range loadedCards(ctx, items) {
			old, ok := cards[id]
			if !ok || card.Modified > old.Modified || (card.Modified == old.Modified && card.Complete && !old.Complete) {
				if !card.Complete && old.Complete {
					card.PreviousComplete = old.Text
				} else if !card.Complete {
					card.PreviousComplete = old.PreviousComplete
				}
				cards[id] = card
				if _, e := db.Exec(`INSERT INTO card_cache(card_id,raw,modified,complete,complete_raw) VALUES(?,?,?,?,CASE WHEN ? THEN ? ELSE '' END) ON CONFLICT(card_id) DO UPDATE SET raw=excluded.raw,modified=excluded.modified,complete=excluded.complete,complete_raw=CASE WHEN excluded.complete THEN excluded.raw ELSE card_cache.complete_raw END`, id, card.Raw, card.Modified, card.Complete, card.Complete, card.Raw); e != nil {
					return e
				}
			}
		}

		return nil
	}
	// 增量同步水位线：已有历史消息且已完成 mid 回填与历史去重时，仅回扫最近 3 天窗口，
	// 覆盖新增、编辑、撤回、表情回应与卡片延迟加载，避免每次同步重扫全部数万条历史消息。
	const incrementalOverlapMs int64 = 3 * 24 * 3600 * 1000
	var maxTS int64
	_ = db.QueryRow(`SELECT coalesce(MAX(timestamp),0) FROM messages`).Scan(&maxTS)
	var midDedupDone string
	_ = db.QueryRow(`SELECT value FROM metadata WHERE key='mid_dedup_done'`).Scan(&midDedupDone)
	var sinceTs int64
	if midDedupDone == "1" {
		if maxTS > incrementalOverlapMs {
			sinceTs = maxTS - incrementalOverlapMs
		} else if maxTS > 0 {
			sinceTs = 1
		}
	}
	var backfillCIDs []string
	if sinceTs > 0 {
		backfillCIDs, e = findBackfillConversations(ctx, db, s, sinceTs)
		if e != nil {
			return 0, e
		}
		if len(backfillCIDs) > 200 {
			sinceTs = 0
			backfillCIDs = nil
		}
	}
	seedNames := loadKnownSenderNames(db)
	var calProfiles map[string]string
	if cal != nil {
		calProfiles, _ = loadChatProfiles(ctx, s)
	}
	resolveCalendarName := func(uid string) string {
		if name := seedNames[uid]; name != "" {
			return cleanDisplayName(name)
		}
		if name := calProfiles[uid]; name != "" {
			return cleanDisplayName(name)
		}
		return ""
	}
	existingByMid, e := loadMessageKeysByMid(db)
	if e != nil {
		return 0, e
	}

	e = scanItems(ctx, s, c.UID, sinceTs, backfillCIDs, seedNames, existingByMid, progress, prepare, func(items []item) error {
		known, err := loadStoredMessageStates(db, items...)
		if err != nil {
			return err
		}
		if err = backfillMessageMIDs(ctx, db, items, known); err != nil {
			return err
		}
		if cal != nil {
			for i := range items {
				if text, ok := cal.scheduleText(items[i].raw, resolveCalendarName); ok {
					items[i].text = text
				}
			}
		}
		applyCards(items, cards, known)
		preserveLoadedCards(items, known)
		markUpgradeableImages(db, c.Root, items, known)
		pending := pendingItems(items, known)
		if len(pending) == 0 {
			return nil
		}
		n, err := writeItems(ctx, db, c, pending, getCandidates, progress)
		count += n
		return err
	})
	if e != nil {
		return count, e
	}
	if e = deduplicateMessages(ctx, db); e != nil {
		return count, e
	}
	if midDedupDone != "1" {
		if _, e = db.ExecContext(ctx, `INSERT OR REPLACE INTO metadata(key,value) VALUES('mid_dedup_done','1')`); e != nil {
			return count, e
		}
	}
	if progress != nil {
		progress("同步头像", 0, 0)
	}
	if e = syncAvatars(ctx, db, c, s, progress); e != nil {
		return count, e
	}
	if progress != nil {
		progress("检查缺失资源", 0, 0)
	}
	if e = backfillImageAssets(db); e != nil {
		return count, e
	}
	var missingAssets int
	if err := db.QueryRow(`SELECT COUNT(*) FROM assets WHERE local_path=''`).Scan(&missingAssets); err != nil {
		return count, err
	}
	if missingAssets > 0 {
		if e = recoverMissingAssets(ctx, db, c.Root, getCandidates(), progress); e != nil {
			return count, e
		}
	}
	if progress != nil {
		progress("尝试补充远程资源", 0, 0)
	}
	if e = downloadMissing(ctx, db, c.Root, progress); e != nil {
		return count, e
	}
	if progress != nil {
		progress("生成缩略图", 0, 0)
	}
	if e = generateThumbnails(ctx, db, c.Root, progress); e != nil {
		return count, e
	}
	return count, nil
}

func refreshConversationNames(ctx context.Context, db *sql.DB, conversations map[string]chatConversation) error {
	rows, err := db.QueryContext(ctx, "SELECT id,name FROM conversations")
	if err != nil {
		return err
	}
	defer rows.Close()
	var changes []chatConversation
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return err
		}
		if c := conversations[id]; c.Title != "" && c.Title != name {
			changes = append(changes, c)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(changes) == 0 {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, c := range changes {
		if _, err = tx.ExecContext(ctx, "UPDATE conversations SET name=? WHERE id=?", c.Title, c.CID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func applyCards(items []item, cards map[string]cardResult, known map[string]storedMessageState) {
	for i := range items {
		if items[i].kind != 2950 {
			continue
		}
		if card, ok := cards[cardInstanceID(items[i].raw)]; ok {
			old := known[items[i].key]
			if !card.Complete && card.PreviousComplete != "" {
				items[i].text = card.PreviousComplete + "\n\n[最新卡片内容未完整解析，显示上次完整内容]"
				continue
			}
			if !card.Complete && old.cardID == cardInstanceID(items[i].raw) && old.body != "" && old.body != "[钉钉工作通知]" && old.body != "[卡片消息]" && !strings.Contains(old.body, "[卡片内容未完整解析]") {
				items[i].text = strings.TrimSuffix(old.body, "\n\n[最新卡片内容未完整解析，显示上次完整内容]") + "\n\n[最新卡片内容未完整解析，显示上次完整内容]"
				continue
			}
			items[i].text = card.Text
			if !card.Complete {
				if items[i].text != "" {
					items[i].text += "\n\n"
				}
				items[i].text += "[卡片内容未完整解析]"
			}
		}
	}
}

func writeItems(ctx context.Context, db *sql.DB, c config, items []item, getCandidates func() map[string][]string, progress func(string, int, int)) (int, error) {
	var e error
	count := 0
	if progress != nil {
		progress("写入 SQLite", 0, len(items))
	}
	for start := 0; start < len(items); start += 200 {
		if e = ctx.Err(); e != nil {
			return count, e
		}
		end := start + 200
		if end > len(items) {
			end = len(items)
		}
		tx, e := db.BeginTx(ctx, nil)
		if e != nil {
			return count, e
		}
		batchCount := 0
		for _, x := range items[start:end] {
			kind := "群聊"
			if x.conversationType == 1 {
				kind = "单聊"
			}
			if e = addConversation(tx, x.cid, x.title, kind, x.timestamp); e != nil {
				break
			}
			body := itemBody(x)
			res, err := tx.Exec(`INSERT OR IGNORE INTO messages(key,conversation_id,sender,sender_id,timestamp,body,content_type,reactions,notice,reply_to,edited,mid) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, x.key, x.cid, x.sender, x.senderID, x.timestamp, body, x.kind, x.reactions, x.notice, x.replyTo, x.edited, x.midKey)
			if err != nil {
				e = err
				break
			}
			n, _ := res.RowsAffected()
			batchCount += int(n)
			if n == 0 {
				if _, e = tx.Exec(`UPDATE messages SET sender_id=CASE WHEN sender_id='' THEN ? ELSE sender_id END,mid=CASE WHEN mid='' THEN ? ELSE mid END,content_type=?,reactions=?,notice=?,reply_to=?,edited=? WHERE key=?`, x.senderID, x.midKey, x.kind, x.reactions, x.notice, x.replyTo, x.edited, x.key); e != nil {
					break
				}
				// 正文变化时才更新，避免无谓的 FTS 重建。
				if _, e = tx.Exec(`UPDATE messages SET body=? WHERE key=? AND body<>?`, body, x.key, body); e != nil {
					break
				}
				if x.sender != "" && x.sender != "未知发送人" {
					if _, e = tx.Exec(`UPDATE messages SET sender=? WHERE key=? AND sender<>?`, x.sender, x.key, x.sender); e != nil {
						break
					}
				}
			}
			if _, e = tx.Exec(`INSERT INTO message_source(message_key,raw_content,raw_attachments) VALUES(?,?,?) ON CONFLICT(message_key) DO UPDATE SET raw_content=excluded.raw_content,raw_attachments=excluded.raw_attachments`, x.key, x.raw, x.attachments); e != nil {
				break
			}
			atts := attachments(x)
			for i, a := range atts {
				name := a.name
				if name == "" {
					name = "附件"
				}
				aid := idHash(x.key + "\x00" + fmt.Sprint(i))
				source := a.path
				if _, err := os.Stat(source); source == "" || err != nil {
					if matched := getCandidates()[strings.ToLower(name)]; len(matched) == 1 {
						source = matched[0]
					}
				}
				kind := "file"
				ext := strings.ToLower(filepath.Ext(name))
				if a.image || x.kind == 2 || strings.Contains("|.jpg|.jpeg|.png|.gif|.webp|.bmp|", "|"+ext+"|") {
					kind = "image"
				}
				local := ""
				upgraded := false
				if filepath.IsAbs(source) && !strings.HasPrefix(source, `\\`) {
					if st, err := os.Stat(source); err == nil && st.Mode().IsRegular() {
						ext := safeExtension(name)
						candidate := filepath.ToSlash(filepath.Join("attachments", aid+ext))
						var existingLocal, optStatus string
						_ = tx.QueryRow(`SELECT coalesce(local_path,''), coalesce(opt_status,'') FROM assets WHERE id=?`, aid).Scan(&existingLocal, &optStatus)
						if existingLocal != "" && optStatus != "" && regularFileExists(filepath.Join(c.Root, filepath.FromSlash(existingLocal))) {
							local = existingLocal
						} else {
							local = candidate
							upgraded, e = copyResourceReplace(source, filepath.Join(c.Root, filepath.FromSlash(local)), kind == "image" && optStatus == "")
							if e != nil {
								break
							}
						}
					}
				}
				_, e = tx.Exec(`INSERT INTO assets(id,message_key,name,source,local_path,kind) VALUES(?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET name=excluded.name, source=CASE WHEN excluded.source<>'' THEN excluded.source ELSE assets.source END, local_path=CASE WHEN excluded.local_path<>'' THEN excluded.local_path ELSE assets.local_path END`, aid, x.key, name, source, local, kind)
				if e != nil {
					break
				}
				if upgraded {
					_, _ = tx.Exec(`DELETE FROM thumbnails WHERE asset_id=?`, aid)
				}
				if a.remote != "" {
					_, e = tx.Exec(`INSERT INTO asset_remote(asset_id,url) VALUES(?,?) ON CONFLICT(asset_id) DO UPDATE SET url=excluded.url`, aid, a.remote)
					if e != nil {
						break
					}
				}
			}
			if e == nil && (x.kind == 102 || x.kind == 2950) && len(atts) == 0 {
				sub := `SELECT id FROM assets WHERE message_key=?`
				if _, e = tx.Exec(`DELETE FROM thumbnails WHERE asset_id IN (`+sub+`)`, x.key); e == nil {
					if _, e = tx.Exec(`DELETE FROM asset_remote WHERE asset_id IN (`+sub+`)`, x.key); e == nil {
						_, e = tx.Exec(`DELETE FROM assets WHERE message_key=?`, x.key)
					}
				}
			} else if e == nil && (x.kind == 2 || x.kind == 3100) && len(atts) > 0 {
				placeholders := make([]string, len(atts))
				args := make([]any, 0, len(atts)+1)
				args = append(args, x.key)
				for i := range atts {
					placeholders[i] = "?"
					args = append(args, idHash(x.key+"\x00"+fmt.Sprint(i)))
				}
				inClause := strings.Join(placeholders, ",")
				sub := `SELECT id FROM assets WHERE message_key=? AND id NOT IN (` + inClause + `)`
				if _, e = tx.Exec(`DELETE FROM thumbnails WHERE asset_id IN (`+sub+`)`, args...); e == nil {
					if _, e = tx.Exec(`DELETE FROM asset_remote WHERE asset_id IN (`+sub+`)`, args...); e == nil {
						_, e = tx.Exec(`DELETE FROM assets WHERE message_key=? AND id NOT IN (`+inClause+`)`, args...)
					}
				}
			}
			if e != nil {
				break
			}
		}
		if e != nil {
			tx.Rollback()
			return count, e
		}
		if e = tx.Commit(); e != nil {
			return count, e
		}
		count += batchCount
		if progress != nil {
			progress("写入 SQLite", end, len(items))
		}
	}

	return count, nil
}

type storedMessageState struct {
	edited         bool
	body           string
	reactions      string
	notice         bool
	sender         string
	cardID         string
	replyTo        string
	mid            string
	dupImageAssets bool
	upgradeImage   bool
}

func loadCachedCards(db *sql.DB) (map[string]cardResult, error) {
	rows, err := db.Query(`SELECT card_id,raw,complete_raw FROM card_cache`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]cardResult{}
	for rows.Next() {
		var id, raw, previous string
		if err = rows.Scan(&id, &raw, &previous); err != nil {
			return nil, err
		}
		findCardObjects([]byte(raw), map[string]bool{id: true}, out)
		if card, ok := out[id]; ok && !card.Complete && previous != "" {
			prior := map[string]cardResult{}
			findCardObjects([]byte(previous), map[string]bool{id: true}, prior)
			if prior[id].Complete {
				card.PreviousComplete = prior[id].Text
				out[id] = card
			}
		}
	}
	return out, rows.Err()
}

func preserveLoadedCards(items []item, known map[string]storedMessageState) {
	for i := range items {
		old := known[items[i].key]
		if (items[i].text == "[钉钉工作通知]" || items[i].text == "[卡片消息]") && old.cardID != "" && old.cardID == cardInstanceID(items[i].raw) && old.body != "" && old.body != "[钉钉工作通知]" && old.body != "[卡片消息]" {
			items[i].text = old.body
		}
	}
}

func batchFilter(items []item) (string, []any) {
	if len(items) == 0 {
		return "", nil
	}
	args := make([]any, len(items))
	for i := range items {
		args[i] = items[i].key
	}
	return " IN (" + strings.Repeat("?,", len(items)-1) + "?)", args
}

func loadStoredMessageStates(db *sql.DB, items ...item) (map[string]storedMessageState, error) {
	filter, args := batchFilter(items)
	where := ""
	if filter != "" {
		where = " WHERE m.key" + filter
	}

	rows, e := db.Query(`SELECT m.key, m.body, m.reactions, m.notice, m.sender, coalesce(m.reply_to,''),m.edited, coalesce(m.mid,''), CASE WHEN m.content_type IN (2900,2950) THEN coalesce((SELECT raw_content FROM message_source WHERE message_key=m.key),'') ELSE '' END FROM messages m`+where, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := make(map[string]storedMessageState, len(items))
	for rows.Next() {
		var k string
		var st storedMessageState
		var notice int
		var raw string
		if e = rows.Scan(&k, &st.body, &st.reactions, &notice, &st.sender, &st.replyTo, &st.edited, &st.mid, &raw); e != nil {
			return nil, e
		}
		st.cardID = cardInstanceID(raw)
		st.notice = notice != 0
		out[k] = st
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	images := len(items) == 0
	for i := range items {
		if items[i].kind == 2 || items[i].kind == 3100 {
			images = true
			break
		}
	}
	if !images {
		return out, nil
	}
	assetFilter := ""
	if filter != "" {
		assetFilter = " AND a.message_key" + filter
	}
	dupRows, e := db.Query(`SELECT a.message_key FROM assets a JOIN messages m ON m.key=a.message_key WHERE m.content_type=2`+assetFilter+` GROUP BY a.message_key HAVING COUNT(*)>1`, args...)
	if e != nil {
		return nil, e
	}
	defer dupRows.Close()
	for dupRows.Next() {
		var k string
		if e = dupRows.Scan(&k); e != nil {
			return nil, e
		}
		st := out[k]
		st.dupImageAssets = true
		out[k] = st
	}
	if e = dupRows.Err(); e != nil {
		return nil, e
	}
	// 图文混排（3100）若同一张图的多个缩放分辨率同时落库，也在下次同步时自动去重。
	mixedRows, e := db.Query(`SELECT a.message_key, coalesce(r.url,'') FROM assets a JOIN messages m ON m.key=a.message_key LEFT JOIN asset_remote r ON r.asset_id=a.id WHERE m.content_type=3100 AND a.kind='image'`+assetFilter, args...)
	if e != nil {
		return nil, e
	}
	defer mixedRows.Close()
	seenBase := map[string]map[string]bool{}
	for mixedRows.Next() {
		var k, u string
		if e = mixedRows.Scan(&k, &u); e != nil {
			return nil, e
		}
		base := imageCanonicalURL(u)
		if base == "" {
			continue
		}
		if seenBase[k] == nil {
			seenBase[k] = map[string]bool{}
		}
		if seenBase[k][base] {
			st := out[k]
			st.dupImageAssets = true
			out[k] = st
			continue
		}
		seenBase[k][base] = true
	}
	return out, mixedRows.Err()
}

// markUpgradeableImages 标记本机已有更清晰图片源或新增远程链接的图片消息，使其在下次同步时自动升级。
func markUpgradeableImages(db *sql.DB, root string, items []item, known map[string]storedMessageState) {
	var args []any
	for i := range items {
		if items[i].kind == 2 || len(items[i].images) > 0 {
			args = append(args, items[i].key)
		}
	}
	if len(args) == 0 {
		return
	}
	filter := " IN (" + strings.Repeat("?,", len(args)-1) + "?)"
	rows, err := db.Query(`SELECT a.message_key, a.local_path, coalesce(a.opt_status,''), coalesce(r.url,'') FROM assets a LEFT JOIN asset_remote r ON r.asset_id=a.id WHERE a.kind='image' AND a.message_key`+filter, args...)
	if err != nil {
		return
	}
	type imgMeta struct {
		localPath  string
		compressed bool
		hasRemote  bool
	}
	stored := map[string]imgMeta{}
	for rows.Next() {
		var k, lp, opt, u string
		if err := rows.Scan(&k, &lp, &opt, &u); err != nil {
			continue
		}
		cur := stored[k]
		if cur.localPath == "" && lp != "" {
			cur.localPath = lp
		}
		if opt != "" {
			cur.compressed = true
		}
		if u != "" {
			cur.hasRemote = true
		}
		stored[k] = cur
	}
	rows.Close()

	for _, x := range items {
		if x.kind != 2 && len(x.images) == 0 {
			continue
		}
		old, ok := known[x.key]
		if !ok {
			continue
		}
		meta := stored[x.key]
		atts := attachments(x)
		needUpgrade := false
		var storedSize int64 = -1
		if meta.localPath != "" {
			if st, err := os.Stat(filepath.Join(root, filepath.FromSlash(meta.localPath))); err == nil && st.Mode().IsRegular() {
				storedSize = st.Size()
			}
		}
		for _, a := range atts {
			if a.remote != "" && !meta.hasRemote {
				needUpgrade = true
				break
			}
			if !meta.compressed && a.path != "" {
				if okSrc, srcSize := fileStatSize(a.path); okSrc && srcSize > storedSize {
					needUpgrade = true
					break
				}
			}
		}
		if needUpgrade {
			old.upgradeImage = true
			known[x.key] = old
		}
	}
}

// pendingItems 只保留新增、正文、表情、通知标记、重复图片或可升级清晰度的消息。
func pendingItems(items []item, known map[string]storedMessageState) []item {
	out := items[:0]
	for _, x := range items {
		old, ok := known[x.key]
		if !ok || old.dupImageAssets || old.upgradeImage || itemBody(x) != old.body || x.reactions != old.reactions || x.notice != old.notice || x.edited != old.edited || x.replyTo != old.replyTo || (x.sender != "" && x.sender != "未知发送人" && x.sender != old.sender) {
			out = append(out, x)
		}
	}
	return out
}

func itemBody(x item) string {
	if x.text == "" {
		return fmt.Sprintf("[未识别消息类型 %d]", x.kind)
	}
	return x.text
}

// backfillImageAssets 为缺少资源记录的图片消息补建记录，兼容新版钉钉不再写 im_image_info 的情况。
func backfillImageAssets(db *sql.DB) error {
	rows, e := db.Query(`SELECT m.key,ms.raw_content FROM messages m JOIN message_source ms ON ms.message_key=m.key WHERE m.content_type=2 AND NOT EXISTS(SELECT 1 FROM assets a WHERE a.message_key=m.key)`)
	if e != nil {
		return e
	}
	type image struct{ key, name, path, remote string }
	var images []image
	for rows.Next() {
		var key, raw string
		if e = rows.Scan(&key, &raw); e != nil {
			rows.Close()
			return e
		}
		var c struct {
			Filepath string `json:"filepath"`
			Filename string `json:"filename"`
			URL      string `json:"url"`
		}
		if json.Unmarshal([]byte(raw), &c) != nil {
			continue
		}
		if _, err := allowedRemote(c.URL); err != nil {
			c.URL = ""
		}
		if !filepath.IsAbs(c.Filepath) && c.URL == "" {
			continue
		}
		name := c.Filename
		if name == "" {
			name = filepath.Base(c.Filepath)
			if name == "." || name == "" {
				name = "图片.jpg"
			}
		}
		images = append(images, image{key: key, name: name, path: c.Filepath, remote: c.URL})
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}
	for _, v := range images {
		id := idHash(v.key + "\x00" + "0")
		if _, e = db.Exec(`INSERT INTO assets(id,message_key,name,source,local_path,kind) VALUES(?,?,?,?,'','image') ON CONFLICT(id) DO UPDATE SET source=excluded.source`, id, v.key, v.name, v.path); e != nil {
			return e
		}
		if v.remote != "" {
			if _, e = db.Exec(`INSERT INTO asset_remote(asset_id,url) VALUES(?,?) ON CONFLICT(asset_id) DO UPDATE SET url=excluded.url`, id, v.remote); e != nil {
				return e
			}
		}
	}
	return nil
}

func recoverMissingAssets(ctx context.Context, db *sql.DB, root string, candidates map[string][]string, progress func(string, int, int)) error {
	rows, e := db.Query(`SELECT id,name,source FROM assets WHERE local_path=''`)
	if e != nil {
		return e
	}
	type missing struct{ id, name, source string }
	var items []missing
	for rows.Next() {
		var v missing
		if e = rows.Scan(&v.id, &v.name, &v.source); e != nil {
			rows.Close()
			return e
		}
		items = append(items, v)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}
	var done atomic.Int64
	if progress != nil {
		progress("检查缺失资源", 0, len(items))
	}
	return forEachConcurrent(ctx, len(items), syncWorkers(), func(ctx context.Context, i int) error {
		if progress != nil {
			defer func() { progress("检查缺失资源", int(done.Add(1)), len(items)) }()
		}
		v := items[i]
		if err := ctx.Err(); err != nil {
			return err
		}
		source := v.source
		if _, err := os.Stat(source); (source == "" || err != nil) && len(candidates[strings.ToLower(v.name)]) == 1 {
			source = candidates[strings.ToLower(v.name)][0]
		}
		if !filepath.IsAbs(source) || strings.HasPrefix(source, `\\`) {
			return nil
		}
		st, err := os.Stat(source)
		if err != nil || !st.Mode().IsRegular() {
			return nil
		}
		rel := filepath.ToSlash(filepath.Join("attachments", v.id+safeExtension(v.name)))
		if err := copyResource(source, filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			return err
		}
		if _, err := db.Exec(`UPDATE assets SET source=?,local_path=? WHERE id=?`, source, rel, v.id); err != nil {
			return err
		}
		return nil
	})
}

func loadMessageKeysByMid(db *sql.DB) (map[string]string, error) {
	rows, err := db.Query(`SELECT conversation_id, mid, key FROM messages WHERE mid<>'' ORDER BY timestamp, key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var cid, mid, key string
		if err = rows.Scan(&cid, &mid, &key); err != nil {
			return nil, err
		}
		k := cid + "\x00" + mid
		if _, exists := out[k]; !exists {
			out[k] = key
		}
	}
	return out, rows.Err()
}

func backfillMessageMIDs(ctx context.Context, db *sql.DB, items []item, known map[string]storedMessageState) error {
	type pair struct{ key, mid string }
	var updates []pair
	for i := range items {
		if items[i].midKey == "" {
			continue
		}
		if st, ok := known[items[i].key]; ok && st.mid == "" {
			updates = append(updates, pair{items[i].key, items[i].midKey})
		}
	}
	if len(updates) == 0 {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `UPDATE messages SET mid=? WHERE key=? AND mid=''`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, u := range updates {
		if _, err = stmt.ExecContext(ctx, u.mid, u.key); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func deduplicateMessages(ctx context.Context, db *sql.DB) error {
	type dupPair struct{ oldKey, keepKey string }
	var removals []dupPair
	seen := map[string]bool{}

	midRows, err := db.QueryContext(ctx, `
		SELECT m.conversation_id, m.mid, m.key
		FROM messages m
		JOIN (
			SELECT conversation_id, mid FROM messages WHERE mid<>'' GROUP BY conversation_id, mid HAVING COUNT(*)>1
		) d ON m.conversation_id=d.conversation_id AND m.mid=d.mid
		ORDER BY m.conversation_id, m.mid, m.timestamp DESC, m.key DESC`)
	if err != nil {
		return err
	}
	lastGroup := ""
	keep := ""
	for midRows.Next() {
		var cid, mid, key string
		if err = midRows.Scan(&cid, &mid, &key); err != nil {
			midRows.Close()
			return err
		}
		g := cid + "\x00" + mid
		if g != lastGroup {
			lastGroup = g
			keep = key
			continue
		}
		if key != keep && !seen[key] {
			seen[key] = true
			removals = append(removals, dupPair{oldKey: key, keepKey: keep})
		}
	}
	if err = midRows.Err(); err != nil {
		midRows.Close()
		return err
	}
	midRows.Close()

	legacyRows, err := db.QueryContext(ctx, `
		SELECT o.key, o.content_type, o.body, coalesce(osrc.raw_content,''),
		       c.key, c.body, coalesce(csrc.raw_content,'')
		FROM messages o
		JOIN messages c
		  ON c.conversation_id=o.conversation_id
		 AND c.sender_id=o.sender_id
		 AND c.timestamp=o.timestamp
		 AND c.content_type=o.content_type
		 AND c.mid<>''
		 AND c.key<>o.key
		LEFT JOIN message_source osrc ON osrc.message_key=o.key
		LEFT JOIN message_source csrc ON csrc.message_key=c.key
		WHERE o.mid=''
		ORDER BY o.key, c.key DESC`)
	if err != nil {
		return err
	}
	for legacyRows.Next() {
		var oldKey, oldBody, oldRaw, keepKey, keepBody, keepRaw string
		var ctype int
		if err = legacyRows.Scan(&oldKey, &ctype, &oldBody, &oldRaw, &keepKey, &keepBody, &keepRaw); err != nil {
			legacyRows.Close()
			return err
		}
		if seen[oldKey] {
			continue
		}
		same := oldBody == keepBody || (oldRaw != "" && oldRaw == keepRaw)
		if !same && ctype == 2950 {
			if cid := cardInstanceID(oldRaw); cid != "" && cid == cardInstanceID(keepRaw) {
				same = true
			}
		}
		if same {
			seen[oldKey] = true
			removals = append(removals, dupPair{oldKey: oldKey, keepKey: keepKey})
		}
	}
	if err = legacyRows.Err(); err != nil {
		legacyRows.Close()
		return err
	}
	legacyRows.Close()

	if len(removals) == 0 {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, r := range removals {
		if err = deleteDuplicateMessage(ctx, tx, r.oldKey, r.keepKey); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func deleteDuplicateMessage(ctx context.Context, tx *sql.Tx, oldKey, keepKey string) error {
	if oldKey == "" || keepKey == "" || oldKey == keepKey {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE messages SET reply_to=? WHERE reply_to=?`, keepKey, oldKey); err != nil {
		return err
	}
	sub := `SELECT id FROM assets WHERE message_key=?`
	for _, q := range []string{
		`DELETE FROM thumbnails WHERE asset_id IN (` + sub + `)`,
		`DELETE FROM asset_remote WHERE asset_id IN (` + sub + `)`,
		`DELETE FROM assets WHERE message_key=?`,
		`DELETE FROM message_source WHERE message_key=?`,
		`DELETE FROM messages WHERE key=?`,
	} {
		if _, err := tx.ExecContext(ctx, q, oldKey); err != nil {
			return err
		}
	}
	return nil
}
