//go:build linux || darwin

package main

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var unixAvatarURLPattern = regexp.MustCompile(`https://static\.dingtalk\.com/media/([A-Za-z0-9_-]+)_[0-9]+_[0-9]+\.(?:jpg|jpeg|png)(?:_[0-9]+x[0-9]+q[0-9]+\.(?:jpg|jpeg|png))?`)

// platformAvatarURLs recovers URLs already recorded by the local client.
func platformAvatarURLs(dataDir string) map[string]string {
	out := map[string]string{}
	files, _ := filepath.Glob(filepath.Join(filepath.Dir(dataDir), "log", "dingtalk_*.log*"))
	sort.Sort(sort.Reverse(sort.StringSlice(files)))
	if len(files) > 8 {
		files = files[:8]
	}
	for _, path := range files {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		scan := bufio.NewScanner(f)
		scan.Buffer(make([]byte, 4096), 2*1024*1024)
		for scan.Scan() {
			for _, m := range unixAvatarURLPattern.FindAllStringSubmatch(scan.Text(), -1) {
				if _, exists := out[m[1]]; !exists {
					out[m[1]] = m[0]
				}
			}
		}
		f.Close()
	}
	return out
}
func platformAvatarURLAllowed(raw string) bool {
	return unixAvatarURLPattern.FindString(raw) == raw && strings.HasPrefix(raw, "https://static.dingtalk.com/media/")
}
