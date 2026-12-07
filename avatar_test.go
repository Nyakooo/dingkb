package main

import (
	"encoding/base64"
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
	// 使用人工合成的占位字节 + 两个 MessagePack uint16 尺寸（height=480, width=640）。
	rawID := base64.RawURLEncoding.EncodeToString([]byte{0x00, 0x00, 0xcd, 0x01, 0xe0, 0xcd, 0x02, 0x80})
	got := avatarMediaURLs("@" + rawID)
	want := "https://down-cdn.dingtalk.com/media/" + rawID + "_640_480.jpg"
	if len(got) != 2 || got[0] != want {
		t.Fatalf("unexpected URLs: %v", got)
	}
	if len(avatarMediaURLs("@../../bad")) != 0 {
		t.Fatal("invalid id accepted")
	}
}
