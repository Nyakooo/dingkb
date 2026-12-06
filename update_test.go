package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCompareSemverAndNewer(t *testing.T) {
	if !isNewerVersion("v1.0.0", "v1.0.1") {
		t.Fatal("v1.0.1 应新于 v1.0.0")
	}
	if isNewerVersion("v1.2.0", "v1.2.0") {
		t.Fatal("相同版本不应判定为新版本")
	}
	if isNewerVersion("v2.0.0", "v1.9.9") {
		t.Fatal("旧版本不应判定为新版本")
	}
	if !isNewerVersion("v1.0.0-rc.1", "v1.0.0") {
		t.Fatal("正式版应新于预发布版")
	}
	if !isNewerVersion("dev", "v0.1.0") {
		t.Fatal("dev 版本应提示可更新到正式 Release")
	}
}

func TestSelectReleaseAsset(t *testing.T) {
	assets := []githubAsset{
		{Name: "checksums.txt"},
		{Name: "dingkb-linux-amd64.tar.gz"},
		{Name: "dingkb-darwin-arm64.tar.gz"},
		{Name: "dingkb-windows-amd64.zip"},
	}
	a, ok := selectReleaseAsset(assets, "linux", "amd64")
	if !ok || a.Name != "dingkb-linux-amd64.tar.gz" {
		t.Fatalf("linux/amd64 匹配错误: %+v %v", a, ok)
	}
	a, ok = selectReleaseAsset(assets, "darwin", "arm64")
	if !ok || a.Name != "dingkb-darwin-arm64.tar.gz" {
		t.Fatalf("darwin/arm64 匹配错误: %+v %v", a, ok)
	}
	a, ok = selectReleaseAsset(assets, "windows", "amd64")
	if !ok || a.Name != "dingkb-windows-amd64.zip" {
		t.Fatalf("windows/amd64 匹配错误: %+v %v", a, ok)
	}
}

func TestFormatProgressBar(t *testing.T) {
	bar := formatProgressBar("下载 dingkb", 512, 1024, time.Second)
	if !strings.Contains(bar, "50.0%") || !strings.Contains(bar, "█") || !strings.Contains(bar, "░") {
		t.Fatalf("进度条格式异常: %q", bar)
	}
	done := formatProgressBar("下载 dingkb", 1024, 1024, time.Second)
	if !strings.Contains(done, "100.0%") {
		t.Fatalf("100%% 进度条异常: %q", done)
	}
}

func TestDownloadWithProgressAndExtract(t *testing.T) {
	payload := bytes.Repeat([]byte("dingkb-binary-data-"), 4096)
	wantSum := sha256.Sum256(payload)
	wantHex := hex.EncodeToString(wantSum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	dir := t.TempDir()
	dest := filepath.Join(dir, "dingkb-linux-amd64")
	var out bytes.Buffer
	gotHex, err := downloadWithProgress(srv.Client(), srv.URL, "下载 dingkb", dest, int64(len(payload)), &out)
	if err != nil {
		t.Fatal(err)
	}
	if gotHex != wantHex {
		t.Fatalf("SHA-256 不匹配: got=%s want=%s", gotHex, wantHex)
	}
	if !strings.Contains(out.String(), "100.0%") || !strings.Contains(out.String(), "█") {
		t.Fatalf("下载输出缺少百分比进度条: %q", out.String())
	}

	// 测试 checksum 解析
	csText := wantHex + "  dingkb-linux-amd64\n"
	if got := parseChecksumFor(csText, "dingkb-linux-amd64"); got != wantHex {
		t.Fatalf("checksum 解析失败: %q", got)
	}

	// 测试 zip 解压
	zipPath := filepath.Join(dir, "pkg.zip")
	zf, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	fw, _ := zw.Create("dingkb")
	_, _ = fw.Write([]byte("zip-bin"))
	zw.Close()
	zf.Close()

	extractedZip := filepath.Join(dir, "from-zip")
	if err = extractBinaryFromArchive(zipPath, "pkg.zip", "linux", extractedZip); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(extractedZip); string(b) != "zip-bin" {
		t.Fatalf("zip 解压内容不符: %q", string(b))
	}

	// 测试 tar.gz 解压
	tgzPath := filepath.Join(dir, "pkg.tar.gz")
	tf, err := os.Create(tgzPath)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(tf)
	tw := tar.NewWriter(gz)
	_ = tw.WriteHeader(&tar.Header{Name: "bin/dingkb", Mode: 0755, Size: 7})
	_, _ = tw.Write([]byte("tgz-bin"))
	tw.Close()
	gz.Close()
	tf.Close()

	extractedTgz := filepath.Join(dir, "from-tgz")
	if err = extractBinaryFromArchive(tgzPath, "pkg.tar.gz", "linux", extractedTgz); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(extractedTgz); string(b) != "tgz-bin" {
		t.Fatalf("tar.gz 解压内容不符: %q", string(b))
	}

	// 测试替换可执行文件
	curExe := filepath.Join(dir, "dingkb-cur")
	_ = os.WriteFile(curExe, []byte("old"), 0755)
	if err = replaceExecutable(curExe, extractedTgz); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(curExe); string(b) != "tgz-bin" {
		t.Fatalf("替换可执行文件失败: %q", string(b))
	}
}
