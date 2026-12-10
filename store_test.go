package main

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPendingItemsSkipsUnchanged(t *testing.T) {
	same := `[{"name":"OK","count":1}]`
	known := map[string]storedMessageState{
		"old":     {body: "旧消息"},
		"same":    {body: "同一正文", reactions: same},
		"changed": {body: "旧正文", reactions: same},
		"notice":  {body: "系统通知"},
	}
	items := []item{
		{key: "old", text: "旧消息"},
		{key: "same", text: "同一正文", reactions: same},
		{key: "changed", text: "新正文", reactions: same},
		{key: "notice", text: "系统通知", notice: true},
		{key: "new", text: "新消息"},
	}
	got := pendingItems(items, known)
	keys := make([]string, 0, len(got))
	for _, x := range got {
		keys = append(keys, x.key)
	}
	if fmt.Sprint(keys) != "[changed notice new]" {
		t.Fatalf("待写入消息不正确: %v", keys)
	}
}

func TestLoadStoredMessageStates(t *testing.T) {
	db, e := openStore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	if _, e = db.Exec(`INSERT INTO conversations(id,name,kind) VALUES('c:1','测试','单聊')`); e != nil {
		t.Fatal(e)
	}
	ms := []struct{ k, body, reactions string }{
		{"a", "你好", ""},
		{"b", "第一行\n第二行", `[{"name":"OK","count":1}]`},
	}
	for _, m := range ms {
		if _, e = db.Exec(`INSERT INTO messages(key,conversation_id,sender,timestamp,body,reactions) VALUES(?,?,?,?,?,?)`, m.k, "c:1", "某人", 1, m.body, m.reactions); e != nil {
			t.Fatal(e)
		}
	}
	known, e := loadStoredMessageStates(db)
	if e != nil {
		t.Fatal(e)
	}
	if len(known) != 2 || known["a"].body != "你好" || known["b"].body != "第一行\n第二行" || known["b"].reactions == "" {
		t.Fatalf("未知状态: %v", known)
	}
}

func TestOpenStoreMigratesReactionsColumn(t *testing.T) {
	root := t.TempDir()
	u := url.URL{Scheme: "file", Opaque: filepath.ToSlash(filepath.Join(root, "dingkb.db"))}
	old, e := sql.Open("sqlite", u.String())
	if e != nil {
		t.Fatal(e)
	}
	if _, e = old.Exec(`CREATE TABLE messages(key TEXT PRIMARY KEY, conversation_id TEXT NOT NULL, sender TEXT NOT NULL, sender_id TEXT NOT NULL DEFAULT '', timestamp INTEGER NOT NULL, body TEXT NOT NULL, content_type INTEGER NOT NULL DEFAULT 0)`); e != nil {
		old.Close()
		t.Fatal(e)
	}
	old.Close()
	db, e := openStore(root)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	for _, q := range []string{
		`INSERT INTO conversations(id,name,kind) VALUES('c','群','群聊')`,
		`INSERT INTO messages(key,conversation_id,sender,timestamp,body,reactions) VALUES('m','c','甲',1,'你好','[{"name":"OK","count":1}]')`,
	} {
		if _, e = db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
}

func TestBackfillImageAssets(t *testing.T) {
	root := t.TempDir()
	db, e := openStore(root)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	source := filepath.Join(root, "source.png")
	if e = os.WriteFile(source, []byte("png"), 0600); e != nil {
		t.Fatal(e)
	}
	raw := fmt.Sprintf(`{"filepath":%q,"filename":"截图.png"}`, source)
	for _, q := range []string{
		`INSERT INTO conversations(id,name,kind) VALUES('c','群','群聊')`,
		`INSERT INTO messages(key,conversation_id,sender,timestamp,body,content_type) VALUES('m','c','甲',1,'[图片]',2)`,
	} {
		if _, e = db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	if _, e = db.Exec(`INSERT INTO message_source(message_key,raw_content,raw_attachments) VALUES('m',?,'')`, raw); e != nil {
		t.Fatal(e)
	}
	if e = backfillImageAssets(db); e != nil {
		t.Fatal(e)
	}
	var name, kind, rel string
	if e = db.QueryRow(`SELECT name,kind,local_path FROM assets WHERE message_key='m'`).Scan(&name, &kind, &rel); e != nil {
		t.Fatal("未补建图片资源", e)
	}
	if name != "截图.png" || kind != "image" {
		t.Fatalf("图片资源字段错误: %s %s", name, kind)
	}
	if e = recoverMissingAssets(context.Background(), db, root, nil, nil); e != nil {
		t.Fatal(e)
	}
	if e = db.QueryRow(`SELECT local_path FROM assets WHERE message_key='m'`).Scan(&rel); e != nil || rel == "" {
		t.Fatal("图片资源未落盘", e)
	}
	if b, e := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel))); e != nil || string(b) != "png" {
		t.Fatal("图片资源内容不符", e)
	}
}

func TestRecoverMissingFromLocalCache(t *testing.T) {
	root := t.TempDir()
	db, e := openStore(root)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	for _, q := range []string{`INSERT INTO conversations(id,name,kind) VALUES('c','群','群聊')`, `INSERT INTO messages(key,conversation_id,sender,timestamp,body) VALUES('m','c','甲',1,'')`, `INSERT INTO assets(id,message_key,name,kind) VALUES('a','m','报告.pdf','file')`} {
		if _, e = db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	source := filepath.Join(root, "source.pdf")
	os.WriteFile(source, []byte("内容"), 0600)
	if e = recoverMissingAssets(context.Background(), db, root, map[string][]string{"报告.pdf": {source}}, nil); e != nil {
		t.Fatal(e)
	}
	var rel string
	if e = db.QueryRow(`SELECT local_path FROM assets WHERE id='a'`).Scan(&rel); e != nil || rel == "" {
		t.Fatal("资源未补充", e)
	}
	if b, e := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel))); e != nil || string(b) != "内容" {
		t.Fatal("资源内容不符", e)
	}
}

func TestBackfillRemoteImage(t *testing.T) {
	db, err := openStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{`INSERT INTO conversations(id,name,kind) VALUES('c','c','群聊')`, `INSERT INTO messages(key,conversation_id,sender,timestamp,body,content_type) VALUES('m','c','a',1,'[图片]',2)`, `INSERT INTO message_source VALUES('m','{"filename":"photo.jpg","url":"https://down-cdn.dingtalk.com/media/test.jpg"}','')`} {
		if _, err = db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err = backfillImageAssets(db); err != nil {
		t.Fatal(err)
	}
	var url, kind string
	if err = db.QueryRow(`SELECT r.url,a.kind FROM assets a JOIN asset_remote r ON r.asset_id=a.id WHERE a.message_key='m'`).Scan(&url, &kind); err != nil || kind != "image" || url != "https://down-cdn.dingtalk.com/media/test.jpg" {
		t.Fatalf("remote image missing: %q %q %v", url, kind, err)
	}
}

func TestMessageQueryIndexesUsed(t *testing.T) {
	db, err := openStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	explain := func(q string, args ...any) string {
		rows, err := db.Query("EXPLAIN QUERY PLAN "+q, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out string
		for rows.Next() {
			var id, parent, notused int
			var detail string
			if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
				t.Fatal(err)
			}
			out += detail + "\n"
		}
		return out
	}

	p1 := explain(`SELECT key FROM messages ORDER BY timestamp DESC, key DESC LIMIT 20`)
	if !strings.Contains(p1, "messages_time") {
		t.Fatalf("全局按时间倒序查询未命中 messages_time 索引:\n%s", p1)
	}
	p2 := explain(`SELECT key FROM messages WHERE sender_id=? ORDER BY timestamp DESC, key DESC LIMIT 20`, "200")
	if !strings.Contains(p2, "messages_sender_time") {
		t.Fatalf("按发送人查近期消息未命中 messages_sender_time 索引:\n%s", p2)
	}
}

func TestUpgradeSmallLocalImageAndRespectCompression(t *testing.T) {
	dir := t.TempDir()
	db, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	small := filepath.Join(dir, "attachments", "a1.jpg")
	if err := os.MkdirAll(filepath.Dir(small), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(small, make([]byte, 100), 0600); err != nil {
		t.Fatal(err)
	}
	bigSrc := filepath.Join(dir, "big_src.jpg")
	if err := os.WriteFile(bigSrc, make([]byte, 5000), 0600); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO conversations(id,name,kind) VALUES('c1','群','群聊')`,
		`INSERT INTO messages(key,conversation_id,sender,timestamp,body,content_type) VALUES('m1','c1','张三',1,'[图片]',2)`,
		`INSERT INTO assets(id,message_key,name,local_path,kind,opt_status) VALUES('a1','m1','a1.jpg','attachments/a1.jpg','image','')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}

	known, err := loadStoredMessageStates(db)
	if err != nil {
		t.Fatal(err)
	}
	items := []item{{key: "m1", kind: 2, text: "[图片]", sender: "张三", images: []attachment{{name: "a1.jpg", path: bigSrc, image: true}}}}
	markUpgradeableImages(db, dir, items, known)
	if !known["m1"].upgradeImage {
		t.Fatalf("未压缩小图出现更大本地源文件时应标记升级")
	}
	upgraded, err := copyResourceReplace(bigSrc, small, true)
	if err != nil || !upgraded {
		t.Fatalf("copyResourceReplace 应升级覆盖小图: upgraded=%v err=%v", upgraded, err)
	}
	if st, err := os.Stat(small); err != nil || st.Size() != 5000 {
		t.Fatalf("升级后文件大小应为 5000，实际=%v %v", st, err)
	}

	// 若用户已压缩过（opt_status != ''），不应再次覆盖回未压缩大图。
	if _, err := db.Exec(`UPDATE assets SET opt_status='compressed' WHERE id='a1'`); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(small, make([]byte, 200), 0600); err != nil {
		t.Fatal(err)
	}
	known2, err := loadStoredMessageStates(db)
	if err != nil {
		t.Fatal(err)
	}
	markUpgradeableImages(db, dir, items, known2)
	if known2["m1"].upgradeImage {
		t.Fatalf("已压缩图片不应被标记为重新覆盖升级")
	}
}
