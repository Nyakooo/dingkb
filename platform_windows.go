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

func redirectWorkerStderr(f *os.File) {
	if f == nil {
		return
	}
	_ = windows.SetStdHandle(windows.STD_ERROR_HANDLE, windows.Handle(f.Fd()))
	os.Stderr = f
}

// startDetachedWorker 启动与父终端和父 Job 彻底脱离的后台进程。
// 优先使用 CREATE_BREAKAWAY_FROM_JOB 直接脱离；若父 Job 禁止 breakaway
// （常见于 IDE 集成终端、Windows Terminal ConPTY 等），则通过系统 WMI 服务
// (WmiPrvSE.exe) 拉起后台进程，彻底跳出父 Job Object；最后再兜底直接启动。
func startDetachedWorker(exe string, stderr *os.File) error {
	if err := startWorkerWithFlags(exe, stderr, winDetachedProcess|winCreateNewProcessGroup|winCreateBreakawayFromJob); err == nil {
		return nil
	}
	if err := startWorkerViaWMI(exe); err == nil {
		return nil
	}
	return startWorkerWithFlags(exe, stderr, winDetachedProcess|winCreateNewProcessGroup)
}

func startWorkerWithFlags(exe string, stderr *os.File, flags uint32) error {
	cmd := exec.Command(exe, "_worker")
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: flags,
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}

func startWorkerViaWMI(exe string) error {
	const script = `$si = New-CimInstance -ClassName Win32_ProcessStartup -Property @{ShowWindow=[uint16]0} -ClientOnly; ` +
		`$res = Invoke-CimMethod -ClassName Win32_Process -MethodName Create -Arguments @{CommandLine=('"' + $env:DINGKB_WORKER_EXE + '" _worker'); ProcessStartupInformation=$si}; ` +
		`if ($res.ReturnValue -ne 0) { exit $res.ReturnValue }`
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", script)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.Env = append(os.Environ(), "DINGKB_WORKER_EXE="+exe)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Run()
}
func openBrowser(url string) {
	cmd := exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", url)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = cmd.Start()
}
