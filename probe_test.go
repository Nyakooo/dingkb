package main

import (
	"crypto/aes"
	"crypto/md5"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProbeWAL(t *testing.T) {
	dirs := discover()
	if len(dirs) != 1 {
		t.Skip()
	}
	d := dirs[0]
	b, e := os.ReadFile(filepath.Join(d, "user_config"))
	if e != nil {
		t.Fatal(e)
	}
	b, e = base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	if e != nil {
		t.Fatal(e)
	}
	var cfg struct {
		Salt string `json:"salt"`
	}
	json.Unmarshal(b, &cfg)
	uid := os.Getenv("DINGKB_PROBE_UID")
	if uid == "" {
		t.Skip()
	}
	h := md5.Sum(pbkdf([]byte(uid+cfg.Salt), []byte("666DingT"), 1000, 32))
	block, _ := aes.NewCipher([]byte(hex.EncodeToString(h[:])[:16]))
	wal, e := os.ReadFile(filepath.Join(d, "DBFiles", "dingtalk.db-wal"))
	if e != nil {
		t.Fatal(e)
	}
	count := 0
	for off := 32; off+24+4096 <= len(wal); off += 24 + 4096 {
		if binary.BigEndian.Uint32(wal[off:]) == 1 {
			p := append([]byte(nil), wal[off+24:off+24+4096]...)
			plain := string(p[:16]) == "SQLite format 3\x00"
			for j := 0; j < len(p); j += 16 {
				block.Decrypt(p[j:j+16], p[j:j+16])
			}
			fmt.Printf("page1 plain=%v decrypt_header=%v\n", plain, string(p[:16]) == "SQLite format 3\x00")
			count++
			break
		}
	}
	fmt.Println("page1 frames", count)
}
func TestProbeSnapshot(t *testing.T) {
	uid := os.Getenv("DINGKB_PROBE_UID")
	if uid == "" {
		t.Skip()
	}
	dirs := discover()
	if len(dirs) != 1 {
		t.Skip()
	}
	p, e := snapshot(config{DataDir: dirs[0], UID: uid, Version: "3"}, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	s, e := openChatDB(p)
	if e != nil {
		t.Fatal(e)
	}
	defer s.db.Close()
	var n int
	if e = s.db.QueryRow("SELECT count(*) FROM tbconversation").Scan(&n); e != nil {
		t.Fatal(e)
	}
	t.Logf("快照校验通过，会话条数: %d", n)
	items, e := readItems(s)
	if e != nil {
		t.Fatal(e)
	}
	t.Logf("解析消息数量: %d", len(items))
}
func TestProbeAutoUID(t *testing.T) {
	if os.Getenv("DINGKB_PROBE_UID") == "" {
		t.Skip()
	}
	dirs := discover()
	if len(dirs) != 1 {
		t.Skip()
	}
	if discoverUID(dirs[0]) == "" {
		t.Fatal("未能发现并验证 UID")
	}
}
