package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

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
