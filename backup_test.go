package main

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestZipMethodFor(t *testing.T) {
	for _, storeName := range []string{"a.jpg", "b.PNG", "c.webp", "d.pdf", "e.zip", "f.mp4"} {
		if got := zipMethodFor(storeName); got != zip.Store {
			t.Fatalf("%s 应使用 Store，实际=%d", storeName, got)
		}
	}
	for _, deflateName := range []string{"dingkb.db", "manifest.json", "note.txt", "doc.md", "icon.svg"} {
		if got := zipMethodFor(deflateName); got != zip.Deflate {
			t.Fatalf("%s 应使用 Deflate，实际=%d", deflateName, got)
		}
	}
}

func TestWriteFullBackupAndHTTPDownload(t *testing.T) {
	rootDir := t.TempDir()
	cfgDir := t.TempDir()

	db, err := openStore(rootDir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if _, err = db.Exec(`INSERT INTO conversations(id,name,kind,latest) VALUES('g1','示例项目群','群聊',1000)`); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO messages(key,conversation_id,sender,sender_id,timestamp,body) VALUES('g1:1','g1','张三','100000001',1000,'全量备份测试消息')`); err != nil {
		t.Fatal(err)
	}

	// 准备静态资源与配置文件
	files := map[string][]byte{
		filepath.Join(rootDir, "attachments", "photo.png"): []byte("fake-png-bytes"),
		filepath.Join(rootDir, "attachments", "notes.txt"): []byte("hello backup text content"),
		filepath.Join(rootDir, "thumbnails", "thumb.jpg"):  []byte("fake-jpg-bytes"),
		filepath.Join(rootDir, "avatars", "100000001.png"): []byte("fake-avatar-bytes"),
		filepath.Join(cfgDir, "config.json"):               []byte(`{"uid":"100000001","version":"3","minutes":10}`),
		filepath.Join(cfgDir, "status.json"):               []byte(`{"count":1}`),
	}
	for p, data := range files {
		if err = os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(p, data, 0600); err != nil {
			t.Fatal(err)
		}
	}

	// 让源连接的统计与 VACUUM INTO 生成的主库快照不同。
	if _, err = db.Exec(`CREATE TEMP TABLE conversations AS SELECT * FROM main.conversations LIMIT 0; CREATE TEMP TABLE messages AS SELECT * FROM main.messages LIMIT 0`); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	manifest, err := writeFullBackup(&buf, db, rootDir, cfgDir)
	if err != nil {
		t.Fatalf("writeFullBackup 失败: %v", err)
	}
	if manifest.Conversations != 1 || manifest.Messages != 1 || manifest.DatabaseSHA == "" {
		t.Fatalf("manifest 统计异常: %+v", manifest)
	}

	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatalf("生成了无效 ZIP: %v", err)
	}
	byName := map[string]*zip.File{}
	for _, f := range zr.File {
		byName[f.Name] = f
	}
	for _, want := range []string{
		"manifest.json",
		"data/dingkb.db",
		"data/attachments/photo.png",
		"data/attachments/notes.txt",
		"data/thumbnails/thumb.jpg",
		"data/avatars/100000001.png",
		"config/config.json",
		"config/status.json",
	} {
		if _, ok := byName[want]; !ok {
			t.Fatalf("ZIP 缺少文件 %s", want)
		}
	}

	// 验证混合压缩策略
	if byName["data/dingkb.db"].Method != zip.Deflate {
		t.Fatalf("dingkb.db 应使用 Deflate，实际=%d", byName["data/dingkb.db"].Method)
	}
	if byName["data/attachments/photo.png"].Method != zip.Store {
		t.Fatalf("photo.png 应使用 Store，实际=%d", byName["data/attachments/photo.png"].Method)
	}
	if byName["data/attachments/notes.txt"].Method != zip.Deflate {
		t.Fatalf("notes.txt 应使用 Deflate，实际=%d", byName["data/attachments/notes.txt"].Method)
	}

	// 解压 data/dingkb.db 验证热快照完整性
	rc, err := byName["data/dingkb.db"].Open()
	if err != nil {
		t.Fatal(err)
	}
	dbBytes, err := io.ReadAll(rc)
	rc.Close()
	if err != nil {
		t.Fatal(err)
	}
	restoredDBPath := filepath.Join(t.TempDir(), "restored.db")
	if err = os.WriteFile(restoredDBPath, dbBytes, 0600); err != nil {
		t.Fatal(err)
	}
	rdb, err := sql.Open("sqlite", restoredDBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer rdb.Close()
	var body string
	if err = rdb.QueryRow(`SELECT body FROM messages WHERE key='g1:1'`).Scan(&body); err != nil || body != "全量备份测试消息" {
		t.Fatalf("快照数据库内容异常: %q %v", body, err)
	}

	// 验证 manifest.json 可正常解析
	mrc, err := byName["manifest.json"].Open()
	if err != nil {
		t.Fatal(err)
	}
	var parsedManifest backupManifest
	if err = json.NewDecoder(mrc).Decode(&parsedManifest); err != nil {
		mrc.Close()
		t.Fatal(err)
	}
	mrc.Close()
	if parsedManifest.TotalFiles != manifest.TotalFiles || parsedManifest.DatabaseSHA != manifest.DatabaseSHA {
		t.Fatalf("manifest.json 内容不一致: %+v", parsedManifest)
	}

	// 验证 Web 接口 /api/admin/backup 在只读连接池下流式输出有效 ZIP
	roDB, err := openReadOnlyStore(rootDir)
	if err != nil {
		t.Fatal(err)
	}
	defer roDB.Close()
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	h := webHandlerWithToken(root, roDB, "100000001", "tok")
	req := httptest.NewRequest("GET", "http://127.0.0.1:52745/api/admin/backup", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/zip" || !strings.Contains(rec.Header().Get("Content-Disposition"), "dingkb-full-backup-") {
		t.Fatalf("HTTP 备份响应头异常: code=%d ct=%q cd=%q", rec.Code, rec.Header().Get("Content-Type"), rec.Header().Get("Content-Disposition"))
	}
	if _, err = zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len())); err != nil {
		t.Fatalf("HTTP 返回的 ZIP 无法解析: %v", err)
	}
}

type boundedBackupFile struct {
	*os.File
	left int
}

func (f *boundedBackupFile) Write(p []byte) (int, error) {
	if len(p) > f.left {
		return 0, io.ErrShortWrite
	}
	f.left -= len(p)
	return f.File.Write(p)
}

func TestBackupRejectsOwnOutput(t *testing.T) {
	root := t.TempDir()
	db, err := openStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`CREATE TABLE padding AS SELECT randomblob(16384)`); err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"attachments", "avatars", "thumbnails"} {
		t.Run(sub, func(t *testing.T) {
			dir := filepath.Join(root, sub, "nested")
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			out, err := os.CreateTemp(dir, ".dingkb-backup-*.zip")
			if err != nil {
				t.Fatal(err)
			}
			defer os.Remove(out.Name())
			defer out.Close()
			_, err = writeFullBackup(&boundedBackupFile{out, 1 << 20}, db, root, "")
			if err == nil || !strings.Contains(err.Error(), "备份输出") {
				t.Fatalf("应拒绝打包自身，实际 %v", err)
			}
		})
	}
}
