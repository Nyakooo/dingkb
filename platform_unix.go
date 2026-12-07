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
		return macDingTalkDirs(home)
	}
	return []string{filepath.Join(home, ".config", "DingTalk"), filepath.Join(home, ".local", "share", "DingTalk")}
}
func macDingTalkDirs(home string) []string {
	return []string{
		filepath.Join(home, "Library", "Application Support", "DingTalkMac"),
		filepath.Join(home, "Library", "Application Support", "DingTalk"),
		filepath.Join(home, "Library", "Containers", "5ZSL2CJU2T.com.dingtalk.mac", "Data", "Library", "Application Support", "DingTalkMac"),
	}
}
func detachWorker(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

func redirectWorkerStderr(f *os.File) {
	if f == nil {
		return
	}
	os.Stderr = f
}

func startDetachedWorker(exe string, stderr *os.File) error {
	cmd := exec.Command(exe, "_worker")
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = stderr
	detachWorker(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}
func openBrowser(url string) {
	name := "xdg-open"
	if runtime.GOOS == "darwin" {
		name = "open"
	}
	_ = exec.Command(name, url).Start()
}
