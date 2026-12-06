//go:build linux || darwin

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
)

func platformConfigDir() string {
	p, err := os.UserConfigDir()
	if err != nil {
		p, _ = os.UserHomeDir()
		p = filepath.Join(p, ".config")
	}
	return p
}
func platformDocuments() string { p, _ := os.UserHomeDir(); return filepath.Join(p, "Documents") }
func dingTalkDirs() []string {
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "darwin" {
		return []string{filepath.Join(home, "Library", "Application Support", "DingTalkMac"), filepath.Join(home, "Library", "Application Support", "DingTalk")}
	}
	return []string{filepath.Join(home, ".config", "DingTalk"), filepath.Join(home, ".local", "share", "DingTalk")}
}
func detachWorker(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
func openBrowser(url string) {
	name := "xdg-open"
	if runtime.GOOS == "darwin" {
		name = "open"
	}
	_ = exec.Command(name, url).Start()
}
