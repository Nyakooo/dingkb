//go:build linux || darwin

package main

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
)

func sampleProcesses() (map[uint32]uint64, int64, int) {
	cpu := map[uint32]uint64{}
	out, err := exec.Command("ps", "-o", "time=,rss=", "-p", strconv.Itoa(os.Getpid())).Output()
	if err != nil {
		return cpu, 0, 0
	}
	f := strings.Fields(string(out))
	if len(f) < 2 {
		return cpu, 0, 0
	}
	parts := strings.Split(f[0], ":")
	var secs float64
	for _, p := range parts {
		v, _ := strconv.ParseFloat(p, 64)
		secs = secs*60 + v
	}
	rss, _ := strconv.ParseInt(f[1], 10, 64)
	cpu[uint32(os.Getpid())] = uint64(secs * 1e7)
	return cpu, rss * 1024, 1
}
