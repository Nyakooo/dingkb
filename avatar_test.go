package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGroupAvatarMedia(t *testing.T) {
	if got := groupAvatarMedia(`$:[{"uId":"1"}]`, "@group1"); got != "@group1" {
		t.Fatalf("应优先群图标: %s", got)
	}
	if got := groupAvatarMedia("@user1", ""); got != "@user1" {
		t.Fatalf("应回退到 icon: %s", got)
	}
	if got := groupAvatarMedia(`$:[{"uId":"1"}]`, ""); got != "" {
		t.Fatalf("成员列表不应作为头像: %s", got)
	}
}

func TestAvatarFileByMedia(t *testing.T) {
	dir := t.TempDir()
	avatarDir := filepath.Join(dir, "AvatarFiles")
	if e := os.MkdirAll(avatarDir, 0700); e != nil {
		t.Fatal(e)
	}
	thumb := filepath.Join(avatarDir, "abc_60x60q90.jpg")
	large := filepath.Join(avatarDir, "abc_640_640.jpg")
	if e := os.WriteFile(thumb, make([]byte, 10), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(large, make([]byte, 100), 0600); e != nil {
		t.Fatal(e)
	}
	if got := avatarFileByMedia(dir, "@abc"); got != large {
		t.Fatalf("未选中大图: %s", got)
	}
	if got := avatarFileByMedia(dir, ""); got != "" {
		t.Fatalf("空 mediaId 不应命中: %s", got)
	}
	if got := avatarFileByMedia(dir, "missing"); got != "" {
		t.Fatalf("不存在的 mediaId 不应命中: %s", got)
	}
}

func TestAvatarMediaURL(t *testing.T) {
	// Encoded metadata ends with two MessagePack uint16 dimensions.
	id := "@lADPEj_RiGhUdKjNC9TNC9A"
	got := avatarMediaURLs(id)
	if len(got) != 2 || got[0] != "https://down-cdn.dingtalk.com/media/lADPEj_RiGhUdKjNC9TNC9A_3024_3028.jpg" {
		t.Fatalf("unexpected URLs: %v", got)
	}
	if len(avatarMediaURLs("@../../bad")) != 0 {
		t.Fatal("invalid id accepted")
	}
}
