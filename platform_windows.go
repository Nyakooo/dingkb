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
const (
	winDetachedProcess        = windows.DETACHED_PROCESS
	winCreateNewProcessGroup  = windows.CREATE_NEW_PROCESS_GROUP
	winCreateBreakawayFromJob = windows.CREATE_BREAKAWAY_FROM_JOB
)

func detachWorker(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: winDetachedProcess | winCreateNewProcessGroup,
	}
}

// startDetachedWorker 启动与父终端和父 Job 彻底脱离的后台进程。
// 若宿主 Job 不允许 breakaway，自动降级为仅脱离控制台与进程组。
func startDetachedWorker(exe string, stderr *os.File) error {
	flagsList := []uint32{
		winDetachedProcess | winCreateNewProcessGroup | winCreateBreakawayFromJob,
		winDetachedProcess | winCreateNewProcessGroup,
	}
	var lastErr error
	for _, flags := range flagsList {
		cmd := exec.Command(exe, "_worker")
		cmd.Stdin = nil
		cmd.Stdout = nil
		cmd.Stderr = stderr
		cmd.SysProcAttr = &syscall.SysProcAttr{
			HideWindow:    true,
			CreationFlags: flags,
		}
		if err := cmd.Start(); err == nil {
			_ = cmd.Process.Release()
			return nil
		} else {
			lastErr = err
		}
	}
	return lastErr
}
func openBrowser(url string) {
	cmd := exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", url)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = cmd.Start()
}
