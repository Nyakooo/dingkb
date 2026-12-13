package main

import (
	"archive/zip"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type backupCategoryStat struct {
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
}

type backupManifest struct {
	Version       int                           `json:"version"`
	CreatedAt     string                        `json:"created_at"`
	Conversations int                           `json:"conversations"`
	Messages      int                           `json:"messages"`
	DatabaseBytes int64                         `json:"database_bytes"`
	DatabaseSHA   string                        `json:"database_sha256"`
	Categories    map[string]backupCategoryStat `json:"categories"`
	TotalFiles    int                           `json:"total_files"`
	TotalBytes    int64                         `json:"total_bytes"`
}

var precompressedExts = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true,
	".avif": true, ".heic": true, ".ico": true,
	".mp4": true, ".mov": true, ".avi": true, ".mkv": true, ".webm": true,
	".mp3": true, ".aac": true, ".m4a": true, ".ogg": true, ".flac": true,
	".zip": true, ".gz": true, ".bz2": true, ".xz": true, ".zst": true, ".7z": true, ".rar": true,
	".pdf": true, ".docx": true, ".xlsx": true, ".pptx": true, ".woff2": true,
}

// zipMethodFor 对已压缩二进制格式使用 Store 零压缩直写，对数据库和文本使用 Deflate 压缩。
func zipMethodFor(name string) uint16 {
	if precompressedExts[strings.ToLower(filepath.Ext(name))] {
		return zip.Store
	}
	return zip.Deflate
}

func defaultBackupName(now time.Time) string {
	return "dingkb-full-backup-" + now.Format("20060102-150405") + ".zip"
}

// writeFullBackup 将数据库热快照、全部静态资源及配置流式写入 ZIP。
func writeFullBackup(w io.Writer, db *sql.DB, root, cfgDir string) (backupManifest, error) {
	now := time.Now()
	manifest := backupManifest{
		Version:    1,
		CreatedAt:  now.Format(time.RFC3339),
		Categories: map[string]backupCategoryStat{},
	}

	tmpDir, err := os.MkdirTemp("", "dingkb-backup-*")
	if err != nil {
		return manifest, fmt.Errorf("创建临时目录失败: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	snapPath := filepath.Join(tmpDir, "dingkb.db")
	if _, err = db.Exec(`VACUUM INTO ?`, snapPath); err != nil {
		return manifest, fmt.Errorf("生成数据库热快照失败: %w", err)
	}

	snapshot, err := sql.Open("sqlite", snapPath)
	if err != nil {
		return manifest, fmt.Errorf("打开备份快照失败: %w", err)
	}
	err = snapshot.QueryRow(`SELECT (SELECT count(*) FROM conversations), (SELECT count(*) FROM messages)`).Scan(&manifest.Conversations, &manifest.Messages)
	snapshot.Close()
	if err != nil {
		return manifest, fmt.Errorf("统计备份快照失败: %w", err)
	}

	var output fs.FileInfo
	if file, ok := w.(fs.File); ok {
		output, err = file.Stat()
		if err != nil {
			return manifest, err
		}
	}

	zw := zip.NewWriter(w)
	buf := make([]byte, 32*1024)

	addFile := func(srcPath, zipPath string, hashDB bool) (int64, string, error) {
		info, err := os.Lstat(srcPath)
		if err != nil {
			return 0, "", err
		}
		if !info.Mode().IsRegular() {
			return 0, "", nil
		}
		if output != nil && os.SameFile(output, info) {
			return 0, "", fmt.Errorf("备份输出不能位于被打包的资源目录内，请更换输出目录")
		}
		f, err := os.Open(srcPath)
		if err != nil {
			return 0, "", err
		}
		defer f.Close()

		hdr, err := zip.FileInfoHeader(info)
		if err != nil {
			return 0, "", err
		}
		hdr.Name = filepath.ToSlash(zipPath)
		hdr.Method = zipMethodFor(zipPath)

		dst, err := zw.CreateHeader(hdr)
		if err != nil {
			return 0, "", err
		}
		var written int64
		var sumHex string
		if hashDB {
			h := sha256.New()
			written, err = io.CopyBuffer(io.MultiWriter(dst, h), f, buf)
			if err != nil {
				return 0, "", err
			}
			sumHex = hex.EncodeToString(h.Sum(nil))
		} else {
			written, err = io.CopyBuffer(dst, f, buf)
			if err != nil {
				return 0, "", err
			}
		}
		manifest.TotalFiles++
		manifest.TotalBytes += written
		return written, sumHex, nil
	}

	// 1. 写入数据库热快照
	dbSize, dbSHA, err := addFile(snapPath, "data/dingkb.db", true)
	if err != nil {
		_ = zw.Close()
		return manifest, fmt.Errorf("写入数据库快照失败: %w", err)
	}
	manifest.DatabaseBytes = dbSize
	manifest.DatabaseSHA = dbSHA
	manifest.Categories["database"] = backupCategoryStat{Files: 1, Bytes: dbSize}

	// 2. 写入全部静态资源目录
	for _, sub := range []string{"attachments", "thumbnails", "avatars"} {
		base := filepath.Join(root, sub)
		var stat backupCategoryStat
		err := filepath.WalkDir(base, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				if os.IsNotExist(walkErr) {
					return nil
				}
				return walkErr
			}
			if d.IsDir() || d.Type()&os.ModeSymlink != 0 {
				return nil
			}
			rel, err := filepath.Rel(base, p)
			if err != nil {
				return err
			}
			n, _, err := addFile(p, filepath.Join("data", sub, rel), false)
			if err != nil {
				if os.IsNotExist(err) {
					return nil
				}
				return err
			}
			if n > 0 || d.Type().IsRegular() {
				stat.Files++
				stat.Bytes += n
			}
			return nil
		})
		if err != nil && !os.IsNotExist(err) {
			_ = zw.Close()
			return manifest, fmt.Errorf("打包 %s 失败: %w", sub, err)
		}
		manifest.Categories[sub] = stat
	}

	// 3. 写入本机配置与状态文件
	if cfgDir != "" {
		var stat backupCategoryStat
		for _, name := range []string{"config.json", "status.json"} {
			p := filepath.Join(cfgDir, name)
			n, _, err := addFile(p, filepath.Join("config", name), false)
			if err != nil {
				if os.IsNotExist(err) {
					continue
				}
				_ = zw.Close()
				return manifest, fmt.Errorf("打包 %s 失败: %w", name, err)
			}
			stat.Files++
			stat.Bytes += n
		}
		manifest.Categories["config"] = stat
	}

	// 4. 写入 manifest.json
	mb, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		_ = zw.Close()
		return manifest, err
	}
	mHdr := &zip.FileHeader{
		Name:     "manifest.json",
		Method:   zip.Deflate,
		Modified: now,
	}
	mw, err := zw.CreateHeader(mHdr)
	if err != nil {
		_ = zw.Close()
		return manifest, err
	}
	if _, err = mw.Write(mb); err != nil {
		_ = zw.Close()
		return manifest, err
	}
	if err = zw.Close(); err != nil {
		return manifest, err
	}
	return manifest, nil
}

func runBackupCLI(args []string) error {
	c, err := loadConfig()
	if err != nil {
		return err
	}
	outPath := defaultBackupName(time.Now())
	if len(args) > 0 && strings.TrimSpace(args[0]) != "" {
		outPath = strings.TrimSpace(args[0])
	}
	if !strings.HasSuffix(strings.ToLower(outPath), ".zip") {
		outPath += ".zip"
	}
	absOut, err := filepath.Abs(outPath)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(absOut), 0700); err != nil {
		return err
	}
	db, err := openStore(c.Root)
	if err != nil {
		return err
	}
	defer db.Close()

	tmp, err := os.CreateTemp(filepath.Dir(absOut), ".dingkb-backup-*.zip")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	t0 := time.Now()
	manifest, err := writeFullBackup(tmp, db, c.Root, configDir())
	if err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmpName, absOut); err != nil {
		return err
	}
	info, _ := os.Stat(absOut)
	var zipSize int64
	if info != nil {
		zipSize = info.Size()
	}
	fmt.Printf("全量备份完成：%s\n共打包 %d 个文件（原始 %.2f MB → 归档 %.2f MB，耗时 %s）\n",
		absOut,
		manifest.TotalFiles,
		float64(manifest.TotalBytes)/(1024*1024),
		float64(zipSize)/(1024*1024),
		time.Since(t0).Round(time.Millisecond),
	)
	return nil
}
