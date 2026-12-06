package main

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// appVersion 可在构建时通过 -ldflags "-X main.appVersion=v1.0.0" 注入。
var appVersion = "dev"

const defaultReleaseAPI = "https://api.github.com/repos/Nyakooo/dingkb/releases/latest"

type githubRelease struct {
	TagName string        `json:"tag_name"`
	Name    string        `json:"name"`
	HTMLURL string        `json:"html_url"`
	Assets  []githubAsset `json:"assets"`
}

type githubAsset struct {
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

func releaseAPIURL() string {
	if u := strings.TrimSpace(os.Getenv("DINGKB_RELEASE_API")); u != "" {
		return u
	}
	return defaultReleaseAPI
}

// compareSemver 比较两个版本号（支持 v 前缀和预发布后缀），返回 -1 / 0 / 1。
func compareSemver(a, b string) int {
	pa, preA, okA := parseSemver(a)
	pb, preB, okB := parseSemver(b)
	if !okA && !okB {
		return strings.Compare(a, b)
	}
	if !okA {
		return -1
	}
	if !okB {
		return 1
	}
	for i := 0; i < 3; i++ {
		if pa[i] < pb[i] {
			return -1
		}
		if pa[i] > pb[i] {
			return 1
		}
	}
	switch {
	case preA == preB:
		return 0
	case preA == "":
		return 1
	case preB == "":
		return -1
	default:
		return strings.Compare(preA, preB)
	}
}

func parseSemver(v string) ([3]int, string, bool) {
	var out [3]int
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(strings.TrimPrefix(v, "v"), "V")
	if v == "" {
		return out, "", false
	}
	if i := strings.IndexByte(v, '+'); i >= 0 {
		v = v[:i]
	}
	pre := ""
	if i := strings.IndexByte(v, '-'); i >= 0 {
		pre = v[i+1:]
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	if len(parts) == 0 || len(parts) > 3 {
		return out, "", false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, "", false
		}
		out[i] = n
	}
	return out, pre, true
}

func isNewerVersion(current, latest string) bool {
	if strings.TrimSpace(latest) == "" {
		return false
	}
	cur := strings.TrimSpace(current)
	if cur == "" || strings.EqualFold(cur, "dev") {
		return true
	}
	return compareSemver(cur, latest) < 0
}

func selectReleaseAsset(assets []githubAsset, goos, goarch string) (githubAsset, bool) {
	osKeys := map[string][]string{
		"linux":   {"linux"},
		"darwin":  {"darwin", "macos", "osx"},
		"windows": {"windows", "win"},
	}[goos]
	archKeys := map[string][]string{
		"amd64": {"amd64", "x86_64", "x64"},
		"arm64": {"arm64", "aarch64"},
		"386":   {"386", "x86", "i386"},
	}[goarch]
	if len(osKeys) == 0 {
		osKeys = []string{goos}
	}
	if len(archKeys) == 0 {
		archKeys = []string{goarch}
	}

	containsAny := func(s string, keys []string) bool {
		for _, k := range keys {
			if strings.Contains(s, k) {
				return true
			}
		}
		return false
	}

	bestScore := -1
	var best githubAsset
	for _, a := range assets {
		low := strings.ToLower(a.Name)
		if strings.HasSuffix(low, ".sha256") || strings.HasSuffix(low, ".sig") || strings.Contains(low, "checksum") {
			continue
		}
		if !containsAny(low, osKeys) || !containsAny(low, archKeys) {
			continue
		}
		score := 1
		if strings.HasPrefix(low, "dingkb") {
			score += 2
		}
		if goos == "windows" && (strings.HasSuffix(low, ".exe") || strings.HasSuffix(low, ".zip")) {
			score += 2
		}
		if goos != "windows" && (strings.HasSuffix(low, ".tar.gz") || strings.HasSuffix(low, ".tgz") || !strings.Contains(filepath.Base(low), ".")) {
			score += 2
		}
		if score > bestScore {
			bestScore = score
			best = a
		}
	}
	return best, bestScore >= 0
}

func findChecksumAsset(assets []githubAsset) (githubAsset, bool) {
	for _, a := range assets {
		low := strings.ToLower(a.Name)
		if strings.Contains(low, "checksum") || strings.Contains(low, "sha256sums") {
			return a, true
		}
	}
	return githubAsset{}, false
}

func parseChecksumFor(content, filename string) string {
	sc := bufio.NewScanner(strings.NewReader(content))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		if name == filename || filepath.Base(name) == filename {
			return strings.ToLower(fields[0])
		}
	}
	return ""
}

func formatSizeMB(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.2f MB", float64(n)/(1024*1024))
	}
}

func formatProgressBar(label string, done, total int64, elapsed time.Duration) string {
	speed := ""
	if sec := elapsed.Seconds(); sec > 0.05 && done > 0 {
		speed = "  " + formatSizeMB(int64(float64(done)/sec)) + "/s"
	}
	if total <= 0 {
		return fmt.Sprintf("%s  %s%s", label, formatSizeMB(done), speed)
	}
	pct := float64(done) * 100 / float64(total)
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	const width = 26
	filled := int(pct * width / 100)
	if filled > width {
		filled = width
	}
	bar := strings.Repeat("█", filled) + strings.Repeat("░", width-filled)
	return fmt.Sprintf("%s [%s] %5.1f%%  %s / %s%s", label, bar, pct, formatSizeMB(done), formatSizeMB(total), speed)
}

func downloadWithProgress(client *http.Client, url, label, destPath string, expectedSize int64, out io.Writer) (string, error) {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "dingkb-updater")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("下载失败（HTTP %d）", resp.StatusCode)
	}
	f, err := os.Create(destPath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	total := resp.ContentLength
	if total <= 0 && expectedSize > 0 {
		total = expectedSize
	}
	var done int64
	h := sha256.New()
	buf := make([]byte, 32*1024)
	start := time.Now()
	lastPrint := time.Time{}

	render := func(force bool) {
		if out == nil {
			return
		}
		now := time.Now()
		if !force && now.Sub(lastPrint) < 60*time.Millisecond {
			return
		}
		lastPrint = now
		fmt.Fprintf(out, "\r%s", formatProgressBar(label, done, total, now.Sub(start)))
	}

	render(true)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				return "", werr
			}
			_, _ = h.Write(buf[:n])
			done += int64(n)
			render(false)
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", rerr
		}
	}
	render(true)
	if out != nil {
		fmt.Fprintln(out)
	}
	if err = f.Sync(); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func fetchLatestRelease(client *http.Client, apiURL string) (githubRelease, error) {
	var rel githubRelease
	req, err := http.NewRequest("GET", apiURL, nil)
	if err != nil {
		return rel, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "dingkb-updater")
	resp, err := client.Do(req)
	if err != nil {
		return rel, fmt.Errorf("连接 GitHub 失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return rel, errors.New("GitHub 仓库尚未发布任何 Release")
	}
	if resp.StatusCode != http.StatusOK {
		return rel, fmt.Errorf("查询 Release 失败（HTTP %d）", resp.StatusCode)
	}
	if err = json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return rel, fmt.Errorf("解析 Release 信息失败: %w", err)
	}
	return rel, nil
}

func extractBinaryFromArchive(assetPath, assetName, goos, outPath string) error {
	low := strings.ToLower(assetName)
	wantName := "dingkb"
	if goos == "windows" {
		wantName = "dingkb.exe"
	}
	matchBin := func(name string) bool {
		base := strings.ToLower(filepath.Base(name))
		return base == wantName || (goos == "windows" && strings.HasPrefix(base, "dingkb") && strings.HasSuffix(base, ".exe")) || (goos != "windows" && base == "dingkb")
	}

	if strings.HasSuffix(low, ".zip") {
		zr, err := zip.OpenReader(assetPath)
		if err != nil {
			return err
		}
		defer zr.Close()
		for _, f := range zr.File {
			if f.FileInfo().IsDir() || !matchBin(f.Name) {
				continue
			}
			rc, err := f.Open()
			if err != nil {
				return err
			}
			defer rc.Close()
			return writeExecutableFile(outPath, rc)
		}
		return fmt.Errorf("压缩包 %s 中未找到 %s", assetName, wantName)
	}

	if strings.HasSuffix(low, ".tar.gz") || strings.HasSuffix(low, ".tgz") {
		f, err := os.Open(assetPath)
		if err != nil {
			return err
		}
		defer f.Close()
		gz, err := gzip.NewReader(f)
		if err != nil {
			return err
		}
		defer gz.Close()
		tr := tar.NewReader(gz)
		for {
			hdr, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return err
			}
			if hdr.Typeflag != tar.TypeReg || !matchBin(hdr.Name) {
				continue
			}
			return writeExecutableFile(outPath, tr)
		}
		return fmt.Errorf("压缩包 %s 中未找到 %s", assetName, wantName)
	}

	// 直接是可执行文件
	src, err := os.Open(assetPath)
	if err != nil {
		return err
	}
	defer src.Close()
	return writeExecutableFile(outPath, src)
}

func writeExecutableFile(path string, r io.Reader) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0755)
	if err != nil {
		return err
	}
	if _, err = io.Copy(f, r); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func replaceExecutable(currentExe, newBin string) error {
	dir := filepath.Dir(currentExe)
	staged := filepath.Join(dir, ".dingkb-update-tmp")
	if runtime.GOOS == "windows" {
		staged += ".exe"
	}
	src, err := os.Open(newBin)
	if err != nil {
		return err
	}
	if err = writeExecutableFile(staged, src); err != nil {
		src.Close()
		return err
	}
	src.Close()
	defer os.Remove(staged)

	if runtime.GOOS == "windows" {
		backup := currentExe + ".old"
		_ = os.Remove(backup)
		if err = os.Rename(currentExe, backup); err != nil {
			return fmt.Errorf("替换可执行文件失败: %w", err)
		}
		if err = os.Rename(staged, currentExe); err != nil {
			_ = os.Rename(backup, currentExe)
			return fmt.Errorf("写入新版本失败: %w", err)
		}
		return nil
	}
	if err = os.Rename(staged, currentExe); err != nil {
		return fmt.Errorf("替换可执行文件失败: %w", err)
	}
	return nil
}

func runUpdate(args []string, out io.Writer) error {
	checkOnly := false
	for _, a := range args {
		if a == "--check" || a == "-c" {
			checkOnly = true
		}
	}
	client := &http.Client{Timeout: 5 * time.Minute}
	apiURL := releaseAPIURL()

	fmt.Fprintf(out, "当前版本：%s\n正在检查 GitHub 最新版本…\n", appVersion)
	rel, err := fetchLatestRelease(client, apiURL)
	if err != nil {
		return err
	}
	if !isNewerVersion(appVersion, rel.TagName) {
		fmt.Fprintf(out, "已是最新版本（%s）。\n", rel.TagName)
		return nil
	}
	fmt.Fprintf(out, "发现新版本：%s\n", rel.TagName)
	if checkOnly {
		if rel.HTMLURL != "" {
			fmt.Fprintf(out, "发布页：%s\n", rel.HTMLURL)
		}
		return nil
	}

	asset, ok := selectReleaseAsset(rel.Assets, runtime.GOOS, runtime.GOARCH)
	if !ok {
		return fmt.Errorf("Release %s 中未找到适用于 %s/%s 的安装包", rel.TagName, runtime.GOOS, runtime.GOARCH)
	}

	tmpDir, err := os.MkdirTemp("", "dingkb-update-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	dlPath := filepath.Join(tmpDir, asset.Name)
	gotSHA, err := downloadWithProgress(client, asset.BrowserDownloadURL, "下载 "+asset.Name, dlPath, asset.Size, out)
	if err != nil {
		return err
	}

	if csAsset, hasCS := findChecksumAsset(rel.Assets); hasCS {
		fmt.Fprintln(out, "正在校验 SHA-256…")
		var csBuf bytes.Buffer
		req, _ := http.NewRequest("GET", csAsset.BrowserDownloadURL, nil)
		req.Header.Set("User-Agent", "dingkb-updater")
		if resp, err := client.Do(req); err == nil {
			_, _ = io.Copy(&csBuf, io.LimitReader(resp.Body, 1<<20))
			resp.Body.Close()
			if want := parseChecksumFor(csBuf.String(), asset.Name); want != "" && want != gotSHA {
				return fmt.Errorf("SHA-256 校验失败：预期 %s，实际 %s", want, gotSHA)
			}
		}
	}

	extracted := filepath.Join(tmpDir, "dingkb-new")
	if err = extractBinaryFromArchive(dlPath, asset.Name, runtime.GOOS, extracted); err != nil {
		return err
	}

	exePath, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(exePath); err == nil {
		exePath = resolved
	}
	if err = replaceExecutable(exePath, extracted); err != nil {
		return err
	}

	fmt.Fprintf(out, "✓ 已成功更新到 %s！\n", rel.TagName)
	if st, err := getStatus(); err == nil && st.Running {
		fmt.Fprintln(out, "提示：检测到后台进程正在运行，请执行 dingkb stop && dingkb start 以启用新版本。")
	}
	return nil
}
