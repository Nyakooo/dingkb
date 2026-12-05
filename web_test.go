package main

import (
	"fmt"
	"net/http/httptest"
	"os"
	"testing"
)

func TestSQLMessagesIncludesReactions(t *testing.T) {
	dir := t.TempDir()
	db, e := openStore(dir)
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
	page, e := sqlMessages(db, "c", "", 10)
	if e != nil {
		t.Fatal(e)
	}
	if len(page.Messages) != 1 || len(page.Messages[0].Reactions) != 1 || page.Messages[0].Reactions[0].Name != "OK" {
		t.Fatalf("表情回应未返回: %+v", page.Messages)
	}
}

func TestWebLocalAccessAndPagination(t *testing.T) {
	dir := t.TempDir()
	db, e := openStore(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	_, e = db.Exec(`INSERT INTO conversations(id,name,kind,latest) VALUES('c','Alice','单聊',2)`)
	if e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 120; i++ {
		_, e = db.Exec(`INSERT INTO messages(key,conversation_id,sender,timestamp,body) VALUES(?,?,?,?,?)`, fmt.Sprintf("%03d", i), "c", "Alice", 100, "hello")
		if e != nil {
			t.Fatal(e)
		}
	}
	root, e := os.OpenRoot(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	h := webHandler(root, db, "token")
	request := func(target, token, host string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", target, nil)
		r.Host = host
		r.Header.Set("X-DingKB-Token", token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := request("http://127.0.0.1:123/api/conversations", "", "127.0.0.1:123"); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if w := request("http://127.0.0.1:123/api/conversations", "token", "evil:123"); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if w := request("http://127.0.0.1:123/api/asset?id=../../dingkb.db", "token", "127.0.0.1:123"); w.Code != 404 {
		t.Fatal(w.Code)
	}
	seen := map[string]bool{}
	cursor := ""
	for {
		page, e := sqlMessages(db, "c", cursor, 50)
		if e != nil {
			t.Fatal(e)
		}
		for _, m := range page.Messages {
			if seen[m.Key] {
				t.Fatal("重复消息")
			}
			seen[m.Key] = true
		}
		if page.Next == "" {
			break
		}
		cursor = page.Next
	}
	if len(seen) != 120 {
		t.Fatalf("消息丢失：%d", len(seen))
	}
}
func TestSearchMessagesAndWildcards(t *testing.T) {
	db, e := openStore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	for _, q := range []string{`INSERT INTO conversations(id,name,kind) VALUES('c','项目组','群聊')`, `INSERT INTO messages(key,conversation_id,sender,timestamp,body) VALUES('1','c','甲',1,'今天进度 100%')`} {
		if _, e = db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	for _, q := range []string{"进度", "今天进", "100%", "项目"} {
		got, e := sqlConversations(db, q)
		if e != nil || len(got) != 1 {
			t.Fatalf("搜索失败 %q %v", q, e)
		}
	}
	got, e := sqlConversations(db, "不存在")
	if e != nil || len(got) != 0 {
		t.Fatal("不应匹配", e)
	}
}
func TestFTSAvailability(t *testing.T) {
	db, e := openStore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	if _, e = db.Exec(`CREATE VIRTUAL TABLE fts_test USING fts5(body, tokenize='trigram')`); e != nil {
		t.Fatal(e)
	}
}
