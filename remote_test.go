package main

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeTransport func(*http.Request) (*http.Response, error)

func (f fakeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestRemoteResourceSafety(t *testing.T) {
	for _, bad := range []string{"http://down.dingtalk.com/x", "https://evil.example/x", "https://down.dingtalk.com.evil.example/x", "https://user@down.dingtalk.com/x", "https://127.0.0.1/x"} {
		if _, e := allowedRemote(bad); e == nil {
			t.Fatal("地址未拒绝")
		}
	}
	client := &http.Client{Transport: fakeTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/octet-stream"}}, Body: io.NopCloser(strings.NewReader("sample")), ContentLength: 6}, nil
	})}
	dest := filepath.Join(t.TempDir(), "a")
	if e := downloadRemote(context.Background(), client, "https://down.dingtalk.com/a", dest); e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile(dest)
	if e != nil || string(b) != "sample" {
		t.Fatal("资源保存失败")
	}
	client.Transport = fakeTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/octet-stream"}}, Body: io.NopCloser(strings.NewReader("<html>登录</html>")), ContentLength: -1}, nil
	})
	if e := downloadRemote(context.Background(), client, "https://down.dingtalk.com/a", filepath.Join(t.TempDir(), "b")); e == nil {
		t.Fatal("错误页面被当作资源")
	}
}

func makeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	im := image.NewRGBA(image.Rect(0, 0, w, h))
	im.Set(0, 0, color.RGBA{R: 120, G: 180, B: 240, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, im); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestStripDingImageResizeSuffixAndBestAttachment(t *testing.T) {
	got := stripDingImageResizeSuffix("https://down-cdn.dingtalk.com/media/demo.jpg_200x200q90.webp")
	want := "https://down-cdn.dingtalk.com/media/demo.jpg"
	if got != want {
		t.Fatalf("去缩放后缀错误: got=%q want=%q", got, want)
	}

	dir := t.TempDir()
	localThumb := filepath.Join(dir, "thumb.jpg")
	if err := os.WriteFile(localThumb, []byte("small-thumb-data"), 0600); err != nil {
		t.Fatal(err)
	}
	best := bestImageAttachment([]attachment{
		{name: "thumb.jpg", path: localThumb, remote: ""},
		{name: "demo.jpg", path: "", remote: "https://down-cdn.dingtalk.com/media/demo.jpg_200x200q90.webp"},
	})
	if best.path != localThumb || best.remote != "https://down-cdn.dingtalk.com/media/demo.jpg_200x200q90.webp" {
		t.Fatalf("bestImageAttachment 未同时保留本地文件与远程链接: %+v", best)
	}
}

func TestAssetFullRemoteProxyAndFallback(t *testing.T) {
	dir := t.TempDir()
	db, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	smallPNG := makeTestPNG(t, 120, 120)
	bigPNG := makeTestPNG(t, 1200, 900)
	if err := os.MkdirAll(filepath.Join(dir, "attachments"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "attachments", "img1.png"), smallPNG, 0600); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO conversations(id,name,kind) VALUES('c1','测试群','群聊')`,
		`INSERT INTO messages(key,conversation_id,sender,timestamp,body,content_type) VALUES('m1','c1','张三',1,'[图片]',2)`,
		`INSERT INTO assets(id,message_key,name,local_path,kind) VALUES('img1','m1','demo.png','attachments/img1.png','image')`,
		`INSERT INTO asset_remote(asset_id,url) VALUES('img1','https://down-cdn.dingtalk.com/media/demo.png_200x200q90.webp')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	h := webHandler(root, db, "1001")

	origClient := remoteAssetClient
	t.Cleanup(func() { remoteAssetClient = origClient })

	// 1. Remote original succeeds: strips resize suffix and returns remote high-res image.
	var requested []string
	remoteAssetClient = func() *http.Client {
		return &http.Client{Transport: fakeTransport(func(r *http.Request) (*http.Response, error) {
			requested = append(requested, r.URL.String())
			return &http.Response{
				StatusCode:    200,
				Header:        http.Header{"Content-Type": []string{"image/png"}},
				Body:          io.NopCloser(bytes.NewReader(bigPNG)),
				ContentLength: int64(len(bigPNG)),
			}, nil
		})}
	}
	req := httptest.NewRequest("GET", "http://127.0.0.1/api/asset?id=img1&full=1", nil)
	req.Host = "127.0.0.1:52745"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 || w.Header().Get("X-Asset-Source") != "remote" || !bytes.Equal(w.Body.Bytes(), bigPNG) {
		t.Fatalf("动态远程原图拉取失败: code=%d source=%q len=%d", w.Code, w.Header().Get("X-Asset-Source"), w.Body.Len())
	}
	if len(requested) != 1 || requested[0] != "https://down-cdn.dingtalk.com/media/demo.png" {
		t.Fatalf("应优先请求去缩放后缀的原图 URL，实际=%v", requested)
	}

	// 2. Remote returns 403: seamlessly falls back to local file.
	remoteAssetClient = func() *http.Client {
		return &http.Client{Transport: fakeTransport(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: 403,
				Header:     http.Header{},
				Body:       io.NopCloser(strings.NewReader("forbidden")),
			}, nil
		})}
	}
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, req)
	if w2.Code != 200 || w2.Header().Get("X-Asset-Source") != "local" || !bytes.Equal(w2.Body.Bytes(), smallPNG) {
		t.Fatalf("远程失败时未回退到本地图片: code=%d source=%q len=%d", w2.Code, w2.Header().Get("X-Asset-Source"), w2.Body.Len())
	}
}

func TestMediaURLCandidatesAndRemoteOnlyImage(t *testing.T) {
	cands := mediaURLCandidates("https://down-cdn.dingtalk.com/media/demo_640_360.jpg")
	if len(cands) != 2 || cands[0] != "https://down-cdn.dingtalk.com/media/demo_640_360.jpg" || cands[1] != "https://down-cdn.dingtalk.com/media/demo_640_360.png" {
		t.Fatalf("mediaURLCandidates 应包含 .jpg 与 .png 回退: %v", cands)
	}

	// 验证 local_path 为空但有 asset_remote 的聊天图片，thumb=1 也能按 .jpg(404)->.png(200) 动态拉取展示
	dir := t.TempDir()
	db, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`INSERT INTO conversations(id,name,kind) VALUES('c1','测试群','群聊')`,
		`INSERT INTO messages(key,conversation_id,sender,timestamp,body,content_type) VALUES('m1','c1','张三',1,'[图片]',2)`,
		`INSERT INTO assets(id,message_key,name,local_path,kind) VALUES('img2','m1','photo.jpg','','image')`,
		`INSERT INTO asset_remote(asset_id,url) VALUES('img2','https://down-cdn.dingtalk.com/media/demo_640_360.jpg')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	byKey, err := loadAssetsByMessageKeys(db, []string{"m1"})
	if err != nil || len(byKey["m1"]) != 1 || !byKey["m1"][0].Available {
		t.Fatalf("带远程链接的未落盘图片应标记 Available=true: %+v %v", byKey, err)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	h := webHandler(root, db, "1001")

	remotePNG := makeTestPNG(t, 320, 180)
	origClient := remoteAssetClient
	t.Cleanup(func() { remoteAssetClient = origClient })
	remoteAssetClient = func() *http.Client {
		return &http.Client{Transport: fakeTransport(func(r *http.Request) (*http.Response, error) {
			if strings.HasSuffix(r.URL.Path, ".jpg") {
				return &http.Response{StatusCode: 404, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("not found"))}, nil
			}
			return &http.Response{
				StatusCode:    200,
				Header:        http.Header{"Content-Type": []string{"image/png"}},
				Body:          io.NopCloser(bytes.NewReader(remotePNG)),
				ContentLength: int64(len(remotePNG)),
			}, nil
		})}
	}

	req := httptest.NewRequest("GET", "http://127.0.0.1/api/asset?id=img2&thumb=1", nil)
	req.Host = "127.0.0.1:52745"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 || w.Header().Get("X-Asset-Source") != "remote" || !bytes.Equal(w.Body.Bytes(), remotePNG) {
		t.Fatalf("未落盘图片远程回退 .png 失败: code=%d source=%q len=%d", w.Code, w.Header().Get("X-Asset-Source"), w.Body.Len())
	}
}
