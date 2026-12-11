package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func seedServiceDB(t *testing.T) (*os.Root, string) {
	t.Helper()
	dir := t.TempDir()
	db, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	t1 := now.Add(-2 * time.Hour).UnixMilli()
	t2 := now.Add(-1 * time.Hour).UnixMilli()
	t3 := now.Add(-10 * 24 * time.Hour).UnixMilli()

	stmts := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO conversations(id,name,kind,latest) VALUES(?,?,?,?)`, []any{"g1", "示例项目群", "群聊", t2}},
		{`INSERT INTO conversations(id,name,kind,latest) VALUES(?,?,?,?)`, []any{"100:200", "张三", "单聊", t1}},
		{`INSERT INTO messages(key,conversation_id,sender,sender_id,timestamp,body,notice) VALUES(?,?,?,?,?,?,?)`, []any{"g1:1", "g1", "张三", "200", t2, "测试环境问题已处理", 0}},
		{`INSERT INTO messages(key,conversation_id,sender,sender_id,timestamp,body,notice) VALUES(?,?,?,?,?,?,?)`, []any{"g1:2", "g1", "李四", "300", t1, "收到，马上验证", 0}},
		{`INSERT INTO messages(key,conversation_id,sender,sender_id,timestamp,body,notice) VALUES(?,?,?,?,?,?,?)`, []any{"g1:3", "g1", "张三", "200", t3, "十天前的历史消息", 0}},
		{`INSERT INTO messages(key,conversation_id,sender,sender_id,timestamp,body,notice) VALUES(?,?,?,?,?,?,?)`, []any{"100:200:1", "100:200", "张三", "200", t1, "单聊里的近期消息", 0}},
		{`INSERT INTO messages(key,conversation_id,sender,sender_id,timestamp,body,notice) VALUES(?,?,?,?,?,?,?)`, []any{"g1:4", "g1", "系统", "0", t2, "系统通知消息", 1}},
	}
	for _, s := range stmts {
		if _, err := db.Exec(s.q, s.args...); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return root, dir
}

func TestParseTimeParam(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.Local)
	ms, err := parseTimeParam("24h", now)
	if err != nil || ms != now.Add(-24*time.Hour).UnixMilli() {
		t.Fatalf("24h 解析异常: %d %v", ms, err)
	}
	ms, err = parseTimeParam("7d", now)
	if err != nil || ms != now.AddDate(0, 0, -7).UnixMilli() {
		t.Fatalf("7d 解析异常: %d %v", ms, err)
	}
	if _, err := parseTimeParam("2026-12-01", now); err != nil {
		t.Fatalf("日期解析失败: %v", err)
	}
	if _, err := parseTimeParam("bad-time", now); err == nil {
		t.Fatal("非法时间应返回错误")
	}
}

func TestRESTfulServiceEndpointsAndAuth(t *testing.T) {
	root, dir := seedServiceDB(t)
	db, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	const tok = "test-secret-token"
	mux := http.NewServeMux()
	registerWorkerServiceRoutes(mux, db, tok)

	// 验证 Web 服务不再暴露 /api/v1/* 与 /mcp
	webH := webHandlerWithToken(root, db, "100", tok)
	wRec := httptest.NewRecorder()
	webH.ServeHTTP(wRec, httptest.NewRequest("GET", "http://127.0.0.1:52745/api/v1/health", nil))
	if wRec.Code != http.StatusNotFound {
		t.Fatalf("Web 服务不应暴露 /api/v1/health，实际=%d", wRec.Code)
	}
	wRec = httptest.NewRecorder()
	mReq := httptest.NewRequest("POST", "http://127.0.0.1:52745/mcp", strings.NewReader(`{}`))
	mReq.Header.Set("Content-Type", "application/json")
	webH.ServeHTTP(wRec, mReq)
	if wRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("Web 服务不应暴露 /mcp，实际=%d", wRec.Code)
	}

	h := mux
	// 无 Token 外部请求应被拒绝
	req := httptest.NewRequest("GET", "http://127.0.0.1:47639/api/v1/health", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("无 Token 应返回 401，实际=%d", rec.Code)
	}

	// Bearer Token 查询健康检查
	req = httptest.NewRequest("GET", "http://127.0.0.1:47639/api/v1/health", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("health 失败: %d %s", rec.Code, rec.Body.String())
	}

	// 自描述参数规范接口
	req = httptest.NewRequest("GET", "http://127.0.0.1:47639/api/v1/schema", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `/api/v1/person/recent`) || !strings.Contains(rec.Body.String(), `get_person_recent_messages`) {
		t.Fatalf("schema 失败: %d %s", rec.Code, rec.Body.String())
	}

	// 查询某人近期消息（7d 内应包含单聊 + 群聊发言共 2 条，不含 10 天前与系统通知）
	req = httptest.NewRequest("GET", "http://127.0.0.1:47639/api/v1/person/recent?name="+url.QueryEscape("张三")+"&since=7d", nil)
	req.Header.Set("X-API-Key", tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("person/recent 失败: %d %s", rec.Code, rec.Body.String())
	}
	var pr messageQueryResult
	if err := json.Unmarshal(rec.Body.Bytes(), &pr); err != nil {
		t.Fatal(err)
	}
	if pr.Count != 2 {
		t.Fatalf("预期 7 天内 2 条消息，实际=%d (%+v)", pr.Count, pr.Messages)
	}

	// 不传 since 时不限制时间窗口，应返回含 10 天前在内的 3 条消息
	req = httptest.NewRequest("GET", "http://127.0.0.1:47639/api/v1/person/recent?name="+url.QueryEscape("张三"), nil)
	req.Header.Set("X-API-Key", tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("person/recent 无 since 失败: %d %s", rec.Code, rec.Body.String())
	}
	var prAll messageQueryResult
	if err := json.Unmarshal(rec.Body.Bytes(), &prAll); err != nil {
		t.Fatal(err)
	}
	if prAll.Count != 3 {
		t.Fatalf("预期不限时间返回 3 条消息，实际=%d", prAll.Count)
	}

	// 查询群组近期消息 + 关键词过滤
	req = httptest.NewRequest("GET", "http://localhost:47639/api/v1/group/recent?name="+url.QueryEscape("示例项目")+"&since=7d&q="+url.QueryEscape("测试环境"), nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("group/recent 失败: %d %s", rec.Code, rec.Body.String())
	}
	var gr messageQueryResult
	if err := json.Unmarshal(rec.Body.Bytes(), &gr); err != nil {
		t.Fatal(err)
	}
	if gr.Count != 1 || !strings.Contains(gr.Messages[0].Body, "测试环境") {
		t.Fatalf("预期群组过滤命中 1 条，实际=%+v", gr)
	}
}

func TestMCPHTTPAndStdio(t *testing.T) {
	_, dir := seedServiceDB(t)
	db, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	const tok = "mcp-token"
	h := http.NewServeMux()
	registerWorkerServiceRoutes(h, db, tok)

	postMCP := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "http://127.0.0.1:47639/mcp", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	rec := postMCP(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"dingkb"`) {
		t.Fatalf("initialize 失败: %d %s", rec.Code, rec.Body.String())
	}

	rec = postMCP(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("notification 应返回 202，实际=%d", rec.Code)
	}

	rec = postMCP(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "get_person_recent_messages") || !strings.Contains(rec.Body.String(), "get_group_recent_messages") ||
		!strings.Contains(rec.Body.String(), "get_forwarded_record") {
		t.Fatalf("tools/list 失败: %d %s", rec.Code, rec.Body.String())
	}

	rec = postMCP(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_group_recent_messages","arguments":{"name":"示例项目","since":"7d"}}}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "马上验证") || !strings.Contains(rec.Body.String(), "测试环境") {
		t.Fatalf("tools/call 失败: %d %s", rec.Code, rec.Body.String())
	}

	// Stdio 模式测试
	in := strings.NewReader("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/list\"}\n{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"tools/call\",\"params\":{\"name\":\"get_person_recent_messages\",\"arguments\":{\"name\":\"张三\",\"scope\":\"direct\",\"since\":\"7d\"}}}\n")
	var out bytes.Buffer
	if err := serveMCPStdio(db, in, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "单聊里的近期消息") {
		t.Fatalf("stdio 输出缺少预期消息: %s", out.String())
	}
}

func TestPersonRecentScopeAllIncludesAssets(t *testing.T) {
	_, dir := seedServiceDB(t)
	db, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if _, err := db.Exec(`INSERT INTO assets(id,message_key,name,source,local_path,kind) VALUES('a1','100:200:1','demo.png','','attachments/a1.png','image')`); err != nil {
		t.Fatal(err)
	}

	allRes, err := servicePersonRecent(db, "张三", "", "all", "7d", "", "", "asc", 20)
	if err != nil {
		t.Fatal(err)
	}
	directRes, err := servicePersonRecent(db, "张三", "", "direct", "7d", "", "", "asc", 20)
	if err != nil {
		t.Fatal(err)
	}
	findAssets := func(msgs []serviceMessage, key string) []serviceAsset {
		for _, m := range msgs {
			if m.Key == key {
				return m.Assets
			}
		}
		return nil
	}
	aAll := findAssets(allRes.Messages, "100:200:1")
	aDirect := findAssets(directRes.Messages, "100:200:1")
	if len(aAll) != 1 || len(aDirect) != 1 || aAll[0] != aDirect[0] {
		t.Fatalf("scope=all 与 scope=direct 的附件不一致: all=%+v direct=%+v", aAll, aDirect)
	}
}
