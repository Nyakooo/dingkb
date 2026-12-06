package main

import (
	"golang.org/x/sys/windows"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

func platformConfigDir() string { return os.Getenv("APPDATA") }
func platformDocuments() string {
	p, err := windows.KnownFolderPath(windows.FOLDERID_Documents, windows.KF_FLAG_DEFAULT)
	if err != nil {
		return filepath.Join(os.Getenv("USERPROFILE"), "Documents")
	}
	return p
}
func dingTalkDirs() []string {
	return []string{filepath.Join(os.Getenv("APPDATA"), "DingTalk"), filepath.Join(os.Getenv("LOCALAPPDATA"), "DingTalk"), filepath.Join(os.Getenv("USERPROFILE"), "DingTalk")}
}
func detachWorker(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x00000200}
}
func openBrowser(url string) {
	cmd := exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", url)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = cmd.Start()
}
