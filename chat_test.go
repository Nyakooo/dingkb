package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestChatStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chat.db")
	db, e := sql.Open("sqlite", path)
	if e != nil {
		t.Fatal(e)
	}
	for _, q := range []string{`CREATE TABLE tbconversation (cid TEXT,title TEXT,type INTEGER,memberCount INTEGER,lastModify INTEGER,top INTEGER,status INTEGER)`, `CREATE TABLE tbmsg_000 (mid INTEGER,cid TEXT,senderId INTEGER,contentType INTEGER,content TEXT,attachments TEXT,createdAt INTEGER,recallStatus INTEGER)`, `CREATE TABLE tbmsg_001 (mid INTEGER,cid TEXT,senderId INTEGER,contentType INTEGER,content TEXT,attachments TEXT,createdAt INTEGER,recallStatus INTEGER)`, `INSERT INTO tbconversation VALUES ('a','项目组',2,3,100,0,1)`, `INSERT INTO tbmsg_000 VALUES (1,'a',7,1,'{"text":"项目进度"}','',100,0)`, `INSERT INTO tbmsg_001 VALUES (2,'a',7,1,'{"text":"今天完成"}','',200,0)`, `INSERT INTO tbmsg_001 VALUES (3,'a',7,1,'{"text":"已撤回"}','',300,1)`} {
		if _, e = db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	db.Close()
	s, e := openChatDB(path)
	if e != nil {
		t.Fatal(e)
	}
	defer s.db.Close()
	c, n, e := s.conversations(10, 0, "项目")
	if e != nil || n != 1 || len(c) != 1 {
		t.Fatalf("%v %d %v", c, n, e)
	}
	m, n, e := s.messages("a", "", 10, 0, 0, 0)
	if e != nil || n != 2 || m[0].Text != "项目进度" || m[1].Text != "今天完成" {
		t.Fatalf("%v %d %v", m, n, e)
	}
	m, n, e = s.messages("", "进度", 10, 0, 0, 0)
	if e != nil || n != 1 || m[0].Text != "项目进度" {
		t.Fatalf("%v %d %v", m, n, e)
	}
}

func TestRealDatabase(t *testing.T) {
	path := os.Getenv("DINGKB_TEST_DB")
	if path == "" {
		t.Skip("DINGKB_TEST_DB not set")
	}
	s, e := openChatDB(path)
	if e != nil {
		t.Fatal(e)
	}
	defer s.db.Close()
	_, n, e := s.conversations(1, 0, "")
	if e != nil {
		t.Fatal(e)
	}
	if n == 0 {
		t.Skip("no conversations")
	}
	_, e = readItems(s)
	if e != nil {
		t.Fatal(e)
	}
}
