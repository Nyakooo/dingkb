package main

import (
	"bufio"
	"crypto/aes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"golang.org/x/sys/windows"
)

type config struct {
	Root    string `json:"root"`
	DataDir string `json:"data_dir"`
	UID     string `json:"uid"`
	Version string `json:"version"`
	Minutes int    `json:"minutes"`
	Token   string `json:"token"`
}

func configDir() string { return filepath.Join(os.Getenv("APPDATA"), "DingKB") }
func loadConfig() (config, error) {
	documents, e := windows.KnownFolderPath(windows.FOLDERID_Documents, windows.KF_FLAG_DEFAULT)
	if e != nil {
		documents = filepath.Join(os.Getenv("USERPROFILE"), "Documents")
	}
	c := config{Root: filepath.Join(documents, "DingKB"), Version: "3", Minutes: 10}
	b, e := os.ReadFile(filepath.Join(configDir(), "config.json"))
	if e == nil {
		e = json.Unmarshal(b, &c)
	} else if os.IsNotExist(e) {
		e = nil
	}
	return c, e
}
func atomicJSON(path string, v any) error {
	b, e := json.MarshalIndent(v, "", "  ")
	if e != nil {
		return e
	}
	return atomicWrite(path, b)
}
func atomicWrite(path string, b []byte) error {
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".dingkb-*")
	if e != nil {
		return e
	}
	name := f.Name()
	defer os.Remove(name)
	if _, e = f.Write(b); e != nil {
		f.Close()
		return e
	}
	if e = f.Sync(); e != nil {
		f.Close()
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	return os.Rename(name, path)
}
func saveConfig(c *config) error {
	if c.Token == "" {
		var b [24]byte
		if _, e := rand.Read(b[:]); e != nil {
			return e
		}
		c.Token = hex.EncodeToString(b[:])
	}
	return atomicJSON(filepath.Join(configDir(), "config.json"), c)
}
func discover() []string {
	out := []string{}
	seen := map[string]bool{}
	for _, base := range []string{filepath.Join(os.Getenv("APPDATA"), "DingTalk"), filepath.Join(os.Getenv("LOCALAPPDATA"), "DingTalk"), filepath.Join(os.Getenv("USERPROFILE"), "DingTalk")} {
		entries, _ := os.ReadDir(base)
		for _, x := range entries {
			if !x.IsDir() || !(strings.HasSuffix(x.Name(), "_v3") || strings.HasSuffix(x.Name(), "_v2")) {
				continue
			}
			p := filepath.Join(base, x.Name())
			if _, e := os.Stat(filepath.Join(p, "DBFiles", "dingtalk.db")); e == nil && !seen[strings.ToLower(p)] {
				seen[strings.ToLower(p)] = true
				out = append(out, p)
			}
		}
	}
	return out
}

func discoverUID(dir string) string {
	files, _ := filepath.Glob(filepath.Join(os.Getenv("APPDATA"), "DingTalk", "log", "gaea.log*"))
	sort.Sort(sort.Reverse(sort.StringSlice(files)))
	re := regexp.MustCompile(`(?:retakeTokenOnStatus success, uid=|real_uid=)([0-9]{9,10})`)
	seen := map[string]bool{}
	db, err := os.Open(filepath.Join(dir, "DBFiles", "dingtalk.db"))
	if err != nil {
		return ""
	}
	defer db.Close()
	head := make([]byte, 16)
	if _, err = io.ReadFull(db, head); err != nil {
		return ""
	}
	for _, path := range files {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		scan := bufio.NewScanner(f)
		scan.Buffer(make([]byte, 4096), 2*1024*1024)
		for scan.Scan() {
			for _, m := range re.FindAllStringSubmatch(scan.Text(), -1) {
				uid := m[1]
				if seen[uid] {
					continue
				}
				seen[uid] = true
				key, err := snapshotKey(config{DataDir: dir, UID: uid, Version: "3"})
				if err != nil {
					continue
				}
				cipher, err := aes.NewCipher(key)
				if err != nil {
					continue
				}
				plain := make([]byte, 16)
				cipher.Decrypt(plain, head)
				if string(plain) == "SQLite format 3\x00" {
					f.Close()
					return uid
				}
			}
		}
		f.Close()
	}
	return ""
}
func initialConfig() (config, error) {
	c, e := loadConfig()
	if e != nil {
		return c, e
	}
	if c.DataDir == "" {
		dirs := discover()
		if len(dirs) == 1 {
			c.DataDir = dirs[0]
			if strings.HasSuffix(c.DataDir, "_v2") {
				c.Version = "2"
				c.UID = strings.TrimSuffix(filepath.Base(c.DataDir), "_v2")
			}
		}
	}
	if c.UID == "" && c.DataDir != "" && c.Version == "3" {
		c.UID = discoverUID(c.DataDir)
	}
	return c, nil
}
