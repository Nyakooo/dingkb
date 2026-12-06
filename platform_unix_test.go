//go:build linux || darwin

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPlatformPaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	base, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := configDir(), filepath.Join(base, "DingKB"); got != want {
		t.Fatalf("configDir = %q, want %q", got, want)
	}
	if got, want := platformDocuments(), filepath.Join(home, "Documents"); got != want {
		t.Fatalf("documents = %q, want %q", got, want)
	}
	if len(dingTalkDirs()) == 0 {
		t.Fatal("no discovery paths")
	}
}
