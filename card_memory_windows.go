package main

import (
	"context"
	"golang.org/x/sys/windows"
	"strings"
	"unsafe"
)

type memoryRegion struct {
	Base, AllocationBase           uintptr
	AllocationProtect              uint32
	padding                        uint32
	Size                           uintptr
	State, Protect, Type, padding2 uint32
}

// The client does not persist these cards in the message database. Scan readable
// process memory in bounded chunks; inaccessible pages and exited clients are skipped.
func loadedCards(ctx context.Context, items []item) map[string]cardResult {
	wanted := map[string]bool{}
	for _, x := range items {
		if x.kind == 2950 {
			if id := cardInstanceID(x.raw); id != "" {
				wanted[id] = true
			}
		}
	}
	out := map[string]cardResult{}
	if len(wanted) == 0 {
		return out
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return out
	}
	defer windows.CloseHandle(snap)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if windows.Process32First(snap, &entry) != nil {
		return out
	}
	query := windows.NewLazySystemDLL("kernel32.dll").NewProc("VirtualQueryEx")
	for {
		if strings.EqualFold(windows.UTF16ToString(entry.ExeFile[:]), "DingTalk.exe") {
			h, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION|windows.PROCESS_VM_READ, false, entry.ProcessID)
			if err == nil {
				scanCardMemory(ctx, h, query, wanted, out)
				windows.CloseHandle(h)
			}
		}
		if ctx.Err() != nil || windows.Process32Next(snap, &entry) != nil {
			break
		}
	}
	return out
}

func scanCardMemory(ctx context.Context, h windows.Handle, query *windows.LazyProc, wanted map[string]bool, out map[string]cardResult) {
	const chunk = 1024 * 1024
	const overlap = 1024 * 1024
	window := make([]byte, chunk+overlap)
	var pos uintptr
	for ctx.Err() == nil {
		var region memoryRegion
		n, _, _ := query.Call(uintptr(h), pos, uintptr(unsafe.Pointer(&region)), unsafe.Sizeof(region))
		if n == 0 {
			return
		}
		end := region.Base + region.Size
		if end <= pos {
			return
		}
		if region.State == 0x1000 && region.Protect&0x101 == 0 {
			tailSize := 0
			for p := region.Base; p < end && ctx.Err() == nil; {
				size := min(uintptr(chunk), end-p)
				var got uintptr
				if size > 0 && windows.ReadProcessMemory(h, p, &window[tailSize], size, &got) == nil && got > 0 {
					data := window[:tailSize+int(got)]
					findCardObjects(data, wanted, out)
					tailSize = min(overlap, len(data))
					copy(window[:tailSize], data[len(data)-tailSize:])
				} else {
					tailSize = 0
				}
				p += size
			}
		}
		pos = end
	}
}
