//go:build linux || darwin

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestUnixAvatarURLsFromLog(t *testing.T) {
	root := t.TempDir()
	account := filepath.Join(root, "account_v3")
	if err := os.MkdirAll(filepath.Join(root, "log"), 0700); err != nil {
		t.Fatal(err)
	}
	log := `loading https://static.dingtalk.com/media/lQDexample_384_384.jpg_75x75q90.jpg, done
https://static.dingtalk.com.evil.test/media/lQDother_1_1.jpg
https://static.dingtalk.com/media/lQDexample_384_384.jpg_60x60q90.jpg`
	if err := os.WriteFile(filepath.Join(root, "log", "dingtalk_2026_12_06.log"), []byte(log), 0600); err != nil {
		t.Fatal(err)
	}
	urls := platformAvatarURLs(account)
	if got := urls["lQDexample"]; got != "https://static.dingtalk.com/media/lQDexample_384_384.jpg_75x75q90.jpg" {
		t.Fatalf("URL = %q", got)
	}
	if len(urls) != 1 {
		t.Fatalf("unexpected URLs: %v", urls)
	}
}
