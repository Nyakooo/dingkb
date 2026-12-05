package main

import (
	"context"
	"crypto/aes"
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixture(t *testing.T) *chatStore {
	t.Helper()
	p := filepath.Join(t.TempDir(), "db")
	db, e := sql.Open("sqlite", p)
	if e != nil {
		t.Fatal(e)
	}
	queries := []string{`CREATE TABLE tbconversation (cid TEXT,title TEXT,type INTEGER,memberCount INTEGER,lastModify INTEGER,top INTEGER,status INTEGER)`, `CREATE TABLE tbuser_profile_v2(uid INTEGER,realName TEXT,nick TEXT)`, `CREATE TABLE im_image_info(cid TEXT,mid INTEGER,local_path TEXT)`, `CREATE TABLE tbmsg_000 (primaryKey INTEGER,mid INTEGER,cid TEXT,senderId INTEGER,contentType INTEGER,content TEXT,attachments TEXT,createdAt INTEGER,recallStatus INTEGER)`, `INSERT INTO tbconversation VALUES ('chat','项目组',2,3,100,0,1)`, `INSERT INTO tbuser_profile_v2 VALUES (7,'张三','')`, `INSERT INTO tbmsg_000 VALUES (1,101,'chat',7,1,'{"text":"消息一"}','',1733014800000,0)`}
	for _, q := range queries {
		if _, e = db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	db.Close()
	s, e := openChatDB(p)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.db.Close() })
	return s
}
func TestExportIncrementalAndEdits(t *testing.T) {
	s := fixture(t)
	root := t.TempDir()
	n, e := exportMessages(root, s)
	if e != nil || n != 1 {
		t.Fatalf("%d %v", n, e)
	}
	idx, e := readIndex(root)
	if e != nil {
		t.Fatal(e)
	}
	var path string
	for _, v := range idx.Messages {
		path = filepath.Join(root, v)
	}
	f, e := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		t.Fatal(e)
	}
	f.WriteString("\n我的笔记\n")
	f.Close()
	n, e = exportMessages(root, s)
	if e != nil || n != 0 {
		t.Fatalf("%d %v", n, e)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "我的笔记") || strings.Count(string(b), "消息一") != 1 {
		t.Fatal("没有保留修改或消息重复")
	}
}
func TestPendingRecovery(t *testing.T) {
	root := t.TempDir()
	idx := indexFile{Messages: map[string]string{}, Conversations: map[string]string{}}
	p := pendingFile{Path: "a/test.md", Keys: []string{"1"}, Marker: "<!-- done -->", Content: "内容\n<!-- done -->", Conversations: map[string]string{"c": "a"}}
	if e := atomicJSON(filepath.Join(root, ".dingkb", "pending.json"), p); e != nil {
		t.Fatal(e)
	}
	if e := atomicWrite(filepath.Join(root, p.Path), []byte(p.Content)); e != nil {
		t.Fatal(e)
	}
	if e := commitPending(root, &idx); e != nil {
		t.Fatal(e)
	}
	b, _ := os.ReadFile(filepath.Join(root, p.Path))
	if strings.Count(string(b), "内容") != 1 || idx.Messages["1"] != p.Path || idx.Conversations["c"] != "a" {
		t.Fatal("恢复失败")
	}
}
func TestSyncEncryptedSnapshot(t *testing.T) {
	s := fixture(t)
	var seq int
	var name, src string
	if e := s.db.QueryRow(`PRAGMA database_list`).Scan(&seq, &name, &src); e != nil {
		t.Fatal(e)
	}
	plain, e := os.ReadFile(src)
	if e != nil {
		t.Fatal(e)
	}
	sum := md5.Sum([]byte("123"))
	key := []byte(hex.EncodeToString(sum[:])[:16])
	cipher, e := aes.NewCipher(key)
	if e != nil {
		t.Fatal(e)
	}
	encrypted := append([]byte(nil), plain...)
	for off := 0; off+4096 <= len(encrypted); off += 4096 {
		for i := off; i < off+4096; i += 16 {
			cipher.Encrypt(encrypted[i:i+16], encrypted[i:i+16])
		}
	}
	base := t.TempDir()
	dir := filepath.Join(base, "account_v2")
	if e = os.MkdirAll(filepath.Join(dir, "DBFiles"), 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(dir, "DBFiles", "dingtalk.db"), encrypted, 0600); e != nil {
		t.Fatal(e)
	}
	c := config{DataDir: dir, UID: "123", Version: "2", Root: filepath.Join(base, "output")}
	for i := 0; i < 2; i++ {
		n, e := syncOnce(c)
		if e != nil || n != 1-i {
			t.Fatalf("cycle %d: count=%d err=%v", i, n, e)
		}
	}
}
func TestCancelExportBeforeWrite(t *testing.T) {
	s := fixture(t)
	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	n, e := exportMessagesContext(ctx, root, s)
	if n != 0 || !errors.Is(e, context.Canceled) {
		t.Fatalf("count=%d error=%v", n, e)
	}
	idx, e := readIndex(root)
	if e != nil || len(idx.Messages) != 0 {
		t.Fatal("取消前不应写入消息")
	}
}
func TestProgressReportsCompletedFiles(t *testing.T) {
	s := fixture(t)
	root := t.TempDir()
	var phases []string
	var lastDone, lastTotal int
	n, e := exportMessagesProgress(context.Background(), root, s, func(phase string, done, total int) {
		phases = append(phases, phase)
		if phase == "写入 Markdown" {
			lastDone, lastTotal = done, total
		}
	})
	if e != nil || n != 1 || lastDone != 1 || lastTotal != 1 {
		t.Fatalf("count=%d progress=%d/%d error=%v", n, lastDone, lastTotal, e)
	}
	if len(phases) < 3 {
		t.Fatal("缺少阶段进度")
	}
	n, e = exportMessagesProgress(context.Background(), root, s, func(phase string, done, total int) {
		if phase == "写入 Markdown" {
			lastDone, lastTotal = done, total
		}
	})
	if e != nil || n != 0 || lastDone != 0 || lastTotal != 0 {
		t.Fatalf("空增量进度错误: %d/%d %v", lastDone, lastTotal, e)
	}
}
