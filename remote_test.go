package main

import (
	"context"
	"io"
	"net/http"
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
