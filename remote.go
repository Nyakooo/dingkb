package main

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

const maxRemoteAssetBytes int64 = 32 << 20

func allowedRemote(raw string) (*url.URL, error) {
	u, e := url.Parse(raw)
	if e != nil || u.Scheme != "https" || !(strings.EqualFold(u.Hostname(), "down.dingtalk.com") || strings.EqualFold(u.Hostname(), "down-cdn.dingtalk.com")) || u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return nil, errors.New("不支持的资源地址")
	}
	return u, nil
}
func downloadRemote(ctx context.Context, client *http.Client, raw, dest string) error {
	return downloadResource(ctx, client, raw, dest, false)
}
func downloadAvatar(ctx context.Context, client *http.Client, raw, dest string) error {
	return downloadResource(ctx, client, raw, dest, true)
}
func downloadResource(ctx context.Context, client *http.Client, raw, dest string, avatar bool) error {
	u, e := allowedRemote(raw)
	if e != nil && avatar && platformAvatarURLAllowed(raw) {
		u, e = url.Parse(raw)
	}
	if e != nil {
		return e
	}
	req, e := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if e != nil {
		return e
	}
	resp, e := client.Do(req)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New("资源服务未返回文件")
	}
	if resp.ContentLength > maxRemoteAssetBytes {
		return errors.New("资源超过大小限制")
	}
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/html") || strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "application/json") {
		return errors.New("资源服务返回非文件内容")
	}
	reader := bufio.NewReader(resp.Body)
	prefix, _ := reader.Peek(512)
	sniff := http.DetectContentType(prefix)
	if strings.Contains(sniff, "text/html") || strings.Contains(sniff, "application/json") {
		return errors.New("资源服务返回非文件内容")
	}
	if e = os.MkdirAll(filepath.Dir(dest), 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(dest), ".download-*")
	if e != nil {
		return e
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	n, e := io.Copy(f, io.LimitReader(reader, maxRemoteAssetBytes+1))
	if e != nil {
		f.Close()
		return e
	}
	if n > maxRemoteAssetBytes {
		f.Close()
		return errors.New("资源超过大小限制")
	}
	if e = f.Sync(); e != nil {
		f.Close()
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	return os.Rename(tmp, dest)
}
func downloadMissing(ctx context.Context, db *sql.DB, root string, progress func(string, int, int)) error {
	rows, e := db.Query(`SELECT a.id,a.name,r.url FROM assets a JOIN asset_remote r ON r.asset_id=a.id WHERE a.local_path='' AND r.last_attempt<? AND (r.url LIKE 'https://down.dingtalk.com/%' OR r.url LIKE 'https://down-cdn.dingtalk.com/%') ORDER BY r.last_attempt LIMIT 8`, time.Now().Add(-6*time.Hour).Unix())
	if e != nil {
		return e
	}
	type remote struct{ id, name, url string }
	var all []remote
	for rows.Next() {
		var r remote
		if e = rows.Scan(&r.id, &r.name, &r.url); e != nil {
			rows.Close()
			return e
		}
		all = append(all, r)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}
	client := &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("重定向次数过多")
		}
		_, err := allowedRemote(req.URL.String())
		return err
	}}
	var done atomic.Int64
	if progress != nil {
		progress("尝试补充远程资源", 0, len(all))
	}
	return forEachConcurrent(ctx, len(all), syncWorkers(), func(ctx context.Context, i int) error {
		if progress != nil {
			defer func() { progress("尝试补充远程资源", int(done.Add(1)), len(all)) }()
		}
		r := all[i]
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := db.Exec(`UPDATE asset_remote SET last_attempt=? WHERE asset_id=?`, time.Now().Unix(), r.id); err != nil {
			return err
		}
		if _, err := allowedRemote(r.url); err != nil {
			return nil
		}
		ext := safeExtension(r.name)
		rel := filepath.ToSlash(filepath.Join("attachments", r.id+ext))
		downloaded := false
		for _, candidate := range mediaURLCandidates(r.url) {
			if err := downloadRemote(ctx, client, candidate, filepath.Join(root, filepath.FromSlash(rel))); err == nil {
				downloaded = true
				break
			}
		}
		if !downloaded {
			return nil
		}
		if _, err := db.Exec(`UPDATE assets SET local_path=? WHERE id=? AND local_path=''`, rel, r.id); err != nil {
			return err
		}
		return nil
	})
}
var remoteAssetClient = func() *http.Client {
	return &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("重定向次数过多")
		}
		_, err := allowedRemote(req.URL.String())
		return err
	}}
}

func fetchRemoteImage(ctx context.Context, client *http.Client, raw string) ([]byte, string, error) {
	u, e := allowedRemote(raw)
	if e != nil {
		return nil, "", e
	}
	req, e := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if e != nil {
		return nil, "", e
	}
	resp, e := client.Do(req)
	if e != nil {
		return nil, "", e
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", errors.New("资源服务未返回文件")
	}
	if resp.ContentLength > maxRemoteAssetBytes {
		return nil, "", errors.New("资源超过大小限制")
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "text/html") || strings.Contains(ct, "application/json") {
		return nil, "", errors.New("资源服务返回非文件内容")
	}
	data, e := io.ReadAll(io.LimitReader(resp.Body, maxRemoteAssetBytes+1))
	if e != nil {
		return nil, "", e
	}
	if len(data) == 0 {
		return nil, "", errors.New("资源为空")
	}
	if int64(len(data)) > maxRemoteAssetBytes {
		return nil, "", errors.New("资源超过大小限制")
	}
	sniff := http.DetectContentType(data)
	if strings.Contains(sniff, "text/html") || strings.Contains(sniff, "application/json") || !strings.HasPrefix(sniff, "image/") {
		return nil, "", errors.New("资源服务返回非图片内容")
	}
	return data, sniff, nil
}

func mediaURLCandidates(remoteURL string) []string {
	candidates := []string{}
	add := func(u string) {
		u = strings.TrimSpace(u)
		if u == "" {
			return
		}
		for _, seen := range candidates {
			if seen == u {
				return
			}
		}
		candidates = append(candidates, u)
	}
	if stripped := stripDingImageResizeSuffix(remoteURL); stripped != "" && stripped != remoteURL {
		add(stripped)
	}
	add(remoteURL)
	// 从 @mediaId 解码出的 down-cdn 链接无法预先区分 .jpg 与 .png，自动互为回退。
	lower := strings.ToLower(remoteURL)
	if strings.HasPrefix(lower, "https://down-cdn.dingtalk.com/media/") {
		if strings.HasSuffix(lower, ".jpg") {
			add(remoteURL[:len(remoteURL)-4] + ".png")
		} else if strings.HasSuffix(lower, ".png") {
			add(remoteURL[:len(remoteURL)-4] + ".jpg")
		}
	}
	return candidates
}

// fetchRemoteOriginalImage 优先尝试去掉钉钉 CDN 缩放后缀拉取高清原图，失败则回退原始链接及 .jpg/.png 变体。
func fetchRemoteOriginalImage(ctx context.Context, client *http.Client, remoteURL string) ([]byte, string, error) {
	candidates := mediaURLCandidates(remoteURL)
	var lastErr error
	for _, u := range candidates {
		data, ct, err := fetchRemoteImage(ctx, client, u)
		if err == nil {
			return data, ct, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("无可用远程链接")
	}
	return nil, "", lastErr
}

func safeExtension(name string) string {
	ext := filepath.Ext(name)
	if len(ext) > 12 {
		return ""
	}
	for _, r := range ext {
		if !(r == '.' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return ""
		}
	}
	return ext
}
