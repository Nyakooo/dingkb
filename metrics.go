package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

type processUsage struct {
	CPUPercent float64 `json:"cpu_percent"`
	MemBytes   int64   `json:"mem_bytes"`
	Count      int     `json:"count"`
}

type diskUsage struct {
	Assets         int64  `json:"assets_bytes"`
	Thumbnails     int64  `json:"thumbnails_bytes"`
	Avatars        int64  `json:"avatars_bytes"`
	Database       int64  `json:"database_bytes"`
	Total          int64  `json:"total_bytes"`
	AssetCount     int    `json:"asset_count"`
	ThumbnailCount int    `json:"thumbnail_count"`
	AvatarCount    int    `json:"avatar_count"`
	AssetsPath     string `json:"assets_path"`
	ThumbnailsPath string `json:"thumbnails_path"`
	AvatarsPath    string `json:"avatars_path"`
	DatabasePath   string `json:"database_path"`
}

type adminMetrics struct {
	Process processUsage `json:"process"`
	Disk    diskUsage    `json:"disk"`
}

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

var (
	procMu      sync.Mutex
	procPrevCPU map[uint32]uint64
	procPrevAt  time.Time
	procCache   struct {
		at time.Time
		v  processUsage
	}
)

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

// currentProcessUsage 返回 DingKB 进程自上次采样以来的 CPU 占用与当前内存。
func currentProcessUsage() processUsage {
	procMu.Lock()
	defer procMu.Unlock()
	now := time.Now()
	if !procCache.at.IsZero() && now.Sub(procCache.at) < time.Second {
		return procCache.v
	}
	cpu, mem, count := sampleProcesses()
	out := processUsage{MemBytes: mem, Count: count}
	if !procPrevAt.IsZero() {
		seconds := now.Sub(procPrevAt).Seconds()
		var delta uint64
		for pid, t := range cpu {
			if prev, ok := procPrevCPU[pid]; ok && t >= prev {
				delta += t - prev
			}
		}
		if seconds > 0 {
			// 进程时间以 100ns 为单位，按逻辑核心数折算成整机百分比。
			out.CPUPercent = float64(delta) / (seconds * 1e7 * float64(runtime.NumCPU())) * 100
		}
	}
	procPrevCPU, procPrevAt = cpu, now
	procCache.at, procCache.v = now, out
	return out
}

var (
	diskMu    sync.Mutex
	diskCache = struct {
		root string
		at   time.Time
		v    diskUsage
	}{}
)

// currentDiskUsage 统计静态资源目录占用，短时间缓存避免频繁遍历。
func currentDiskUsage(root string, refresh bool) diskUsage {
	diskMu.Lock()
	defer diskMu.Unlock()
	if !refresh && diskCache.root == root && time.Since(diskCache.at) < 5*time.Second {
		return diskCache.v
	}
	v := scanDiskUsage(root)
	diskCache.root, diskCache.at, diskCache.v = root, time.Now(), v
	return v
}

func scanDiskUsage(root string) diskUsage {
	v := diskUsage{}
	add := func(dir string, bytes, count *int64) {
		_ = filepath.WalkDir(filepath.Join(root, dir), func(p string, d os.DirEntry, e error) error {
			if e != nil || d == nil || !d.Type().IsRegular() {
				return nil
			}
			if info, err := d.Info(); err == nil {
				*bytes += info.Size()
				*count = *count + 1
			}
			return nil
		})
	}
	var ac, tc, vc int64
	add("attachments", &v.Assets, &ac)
	add("thumbnails", &v.Thumbnails, &tc)
	add("avatars", &v.Avatars, &vc)
	v.AssetCount, v.ThumbnailCount, v.AvatarCount = int(ac), int(tc), int(vc)
	v.AssetsPath = filepath.Join(root, "attachments")
	v.ThumbnailsPath = filepath.Join(root, "thumbnails")
	v.AvatarsPath = filepath.Join(root, "avatars")
	v.DatabasePath = filepath.Join(root, "dingkb.db")
	if info, e := os.Stat(v.DatabasePath); e == nil {
		v.Database = info.Size()
	}
	v.Total = v.Assets + v.Thumbnails + v.Avatars + v.Database
	return v
}
