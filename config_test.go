package main

import (
	"crypto/aes"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
)

func TestDiscoverUIDFromAccountLog(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "account_v3")
	if err := os.MkdirAll(filepath.Join(dir, "DBFiles"), 0700); err != nil {
		t.Fatal(err)
	}
	uid := "123456789"
	raw := base64.StdEncoding.EncodeToString([]byte(`{"salt":"0123456789abcdef0123456789abcdef"}`))
	if err := os.WriteFile(filepath.Join(dir, "user_config"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	key, err := snapshotKey(config{DataDir: dir, UID: uid, Version: "3"})
	if err != nil {
		t.Fatal(err)
	}
	cipher, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	head := make([]byte, 16)
	cipher.Encrypt(head, []byte("SQLite format 3\x00"))
	if err = os.WriteFile(filepath.Join(dir, "DBFiles", "dingtalk.db"), head, 0600); err != nil {
		t.Fatal(err)
	}
	logdir := filepath.Join(base, "log")
	if err = os.MkdirAll(logdir, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(logdir, "dingtalk_2026_12_06.log"), []byte("userId:987654321\nmyOpenId="+uid+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := discoverUID(dir); got != uid {
		t.Fatalf("UID discovery failed: %q", got)
	}
}

func TestMacLayoutEncryptedSync(t *testing.T) {
	source := fixture(t)
	var seq int
	var label, plainPath string
	if err := source.db.QueryRow(`PRAGMA database_list`).Scan(&seq, &label, &plainPath); err != nil {
		t.Fatal(err)
	}
	plain, err := os.ReadFile(plainPath)
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	base := filepath.Join(home, "Library", "Containers", "5ZSL2CJU2T.com.dingtalk.mac", "Data", "Library", "Application Support", "DingTalkMac")
	dir := filepath.Join(base, "account_v3")
	if err = os.MkdirAll(filepath.Join(dir, "DBFiles"), 0700); err != nil {
		t.Fatal(err)
	}
	cfg := config{DataDir: dir, UID: "123456789", Version: "3", Root: filepath.Join(home, "archive")}
	encoded := base64.StdEncoding.EncodeToString([]byte(`{"salt":"0123456789abcdef0123456789abcdef"}`))
	if err = os.WriteFile(filepath.Join(dir, "user_config"), []byte(encoded), 0600); err != nil {
		t.Fatal(err)
	}
	key, err := snapshotKey(cfg)
	if err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	for off := 0; off+16 <= len(plain); off += 16 {
		block.Encrypt(plain[off:off+16], plain[off:off+16])
	}
	if err = os.WriteFile(filepath.Join(dir, "DBFiles", "dingtalk.db"), plain, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Join(base, "log"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(base, "log", "dingtalk_2026_12_06.log"), []byte("myOpenId="+cfg.UID+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if uid := discoverUID(dir); uid != cfg.UID {
		t.Fatalf("UID = %q", uid)
	}
	for i := 0; i < 2; i++ {
		n, err := syncOnce(cfg)
		if err != nil || n != 1-i {
			t.Fatalf("sync %d: count=%d error=%v", i, n, err)
		}
	}
}
