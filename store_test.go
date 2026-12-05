package main

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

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
