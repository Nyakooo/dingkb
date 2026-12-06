package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var (
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	procCreateToolhelp32Snapshot = kernel32.NewProc("CreateToolhelp32Snapshot")
	procProcess32FirstW          = kernel32.NewProc("Process32FirstW")
	procProcess32NextW           = kernel32.NewProc("Process32NextW")
	procOpenProcess              = kernel32.NewProc("OpenProcess")
	procGetProcessTimes          = kernel32.NewProc("GetProcessTimes")
	procCloseHandle              = kernel32.NewProc("CloseHandle")
	psapi                        = syscall.NewLazyDLL("psapi.dll")
	procGetProcessMemoryInfo     = psapi.NewProc("GetProcessMemoryInfo")
)

type filetime struct {
	low  uint32
	high uint32
}

func (f filetime) value() uint64 { return uint64(f.high)<<32 | uint64(f.low) }

type processEntry32 struct {
	size            uint32
	cntUsage        uint32
	processID       uint32
	defaultHeapID   uintptr
	moduleID        uint32
	cntThreads      uint32
	parentProcessID uint32
	priClassBase    int32
	flags           uint32
	exeFile         [260]uint16
}

type processMemoryCounters struct {
	cb                         uint32
	pageFaultCount             uint32
	peakWorkingSetSize         uintptr
	workingSetSize             uintptr
	quotaPeakPagedPoolUsage    uintptr
	quotaPagedPoolUsage        uintptr
	quotaPeakNonPagedPoolUsage uintptr
	quotaNonPagedPoolUsage     uintptr
	pagefileUsage              uintptr
	peakPagefileUsage          uintptr
}

// sampleProcesses 汇总所有同名 DingKB 进程的 CPU 时间与工作集内存。
func sampleProcesses() (map[uint32]uint64, int64, int) {
	cpu := map[uint32]uint64{}
	exe, e := os.Executable()
	if e != nil {
		return cpu, 0, 0
	}
	target := strings.ToLower(filepath.Base(exe))
	snap, _, _ := procCreateToolhelp32Snapshot.Call(0x2, 0) // TH32CS_SNAPPROCESS
	if snap == ^uintptr(0) {
		return cpu, 0, 0
	}
	defer procCloseHandle.Call(snap)
	var entry processEntry32
	entry.size = uint32(unsafe.Sizeof(entry))
	ok, _, _ := procProcess32FirstW.Call(snap, uintptr(unsafe.Pointer(&entry)))
	var mem int64
	var count int
	for ok != 0 {
		name := strings.ToLower(syscall.UTF16ToString(entry.exeFile[:]))
		if name == target {
			h, _, _ := procOpenProcess.Call(0x1000, 0, uintptr(entry.processID)) // PROCESS_QUERY_LIMITED_INFORMATION
			if h != 0 {
				var created, exited, kernel, user filetime
				if r, _, _ := procGetProcessTimes.Call(h,
					uintptr(unsafe.Pointer(&created)),
					uintptr(unsafe.Pointer(&exited)),
					uintptr(unsafe.Pointer(&kernel)),
					uintptr(unsafe.Pointer(&user)),
				); r != 0 {
					cpu[entry.processID] = kernel.value() + user.value()
					count++
				}
				var mc processMemoryCounters
				mc.cb = uint32(unsafe.Sizeof(mc))
				if r, _, _ := procGetProcessMemoryInfo.Call(h, uintptr(unsafe.Pointer(&mc)), uintptr(mc.cb)); r != 0 {
					mem += int64(mc.workingSetSize)
				}
				procCloseHandle.Call(h)
			}
		}
		entry.size = uint32(unsafe.Sizeof(entry))
		ok, _, _ = procProcess32NextW.Call(snap, uintptr(unsafe.Pointer(&entry)))
	}
	return cpu, mem, count
}
