//go:build windows

package main

import (
	"os"
	"os/exec"
	"testing"

	"golang.org/x/sys/windows"
)

func TestDetachWorkerFlags(t *testing.T) {
	cmd := exec.Command("cmd.exe")
	detachWorker(cmd)
	if cmd.SysProcAttr == nil {
		t.Fatal("SysProcAttr should not be nil")
	}
	if !cmd.SysProcAttr.HideWindow {
		t.Fatal("HideWindow should be true")
	}
	want := uint32(windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP)
	if cmd.SysProcAttr.CreationFlags&want != want {
		t.Fatalf("CreationFlags = 0x%x, want bits 0x%x", cmd.SysProcAttr.CreationFlags, want)
	}
}

func TestOpenWorkerLogTruncatesOversizedFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)

	f := openWorkerLog()
	if f == nil {
		t.Fatal("openWorkerLog returned nil")
	}
	f.Close()
	p := workerLogPath()
	if err := os.Truncate(p, workerLogMaxBytes+1024); err != nil {
		t.Fatal(err)
	}

	f2 := openWorkerLog()
	if f2 == nil {
		t.Fatal("second openWorkerLog returned nil")
	}
	f2.Close()

	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != 0 {
		t.Fatalf("expected oversized log to be truncated, got size %d", info.Size())
	}
}
