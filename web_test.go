package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSQLMessagesIncludesReactions(t *testing.T) {
	dir := t.TempDir()
	db, e := openStore(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	for _, q := range []string{
		`INSERT INTO conversations(id,name,kind) VALUES('c','群','群聊')`,
		`INSERT INTO messages(key,conversation_id,sender,timestamp,body,reactions) VALUES('m','c','甲',1,'你好','[{"name":"OK","count":1}]')`,
	} {
		if _, e = db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	page, e := sqlMessages(db, "c", "", "", 10)
	if e != nil {
		t.Fatal(e)
	}
	if len(page.Messages) != 1 || len(page.Messages[0].Reactions) != 1 || page.Messages[0].Reactions[0].Name != "OK" {
		t.Fatalf("表情回应未返回: %+v", page.Messages)
	}
}

func TestSQLMessagesShareLinkFromStoredSource(t *testing.T) {
	db, err := openStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`INSERT INTO conversations(id,name,kind) VALUES('c','文件小助手','单聊')`,
		`INSERT INTO messages(key,conversation_id,sender,timestamp,body,content_type) VALUES('m','c','甲',1,'[分享链接](https://example.com/old)',102)`,
		`INSERT INTO message_source VALUES('m','{"attachments":[{"url":"https://example.com/path?a=1&b=2","extension":{"title":"分享链接"}}]}','')`,
	} {
		if _, err = db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	page, err := sqlMessages(db, "c", "", "", 10)
	if err != nil || len(page.Messages) != 1 || page.Messages[0].LinkTitle != "分享链接" ||
		page.Messages[0].LinkURL != "https://example.com/path?a=1&b=2" {
		t.Fatalf("unexpected share link: %+v, %v", page, err)
	}
}

func TestConversationAvatarID(t *testing.T) {
	db, e := openStore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	for _, q := range []string{
		`INSERT INTO conversations(id,name,kind) VALUES('1001:2002','张三','单聊')`,
		`INSERT INTO conversations(id,name,kind) VALUES('3003','群','群聊')`,
		`INSERT INTO avatars(uid,local_path) VALUES('2002','avatars/u.jpg')`,
		`INSERT INTO avatars(uid,local_path) VALUES('g:3003','avatars/g.jpg')`,
	} {
		if _, e = db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	list, e := sqlConversations(db, "1001", "")
	if e != nil {
		t.Fatal(e)
	}
	got := map[string]string{}
	for _, c := range list {
		got[c.ID] = c.AvatarID
	}
	if got["1001:2002"] != "2002" || got["3003"] != "g:3003" {
		t.Fatalf("会话头像映射错误: %v", got)
	}
}

func TestAdminEndpoints(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	root := filepath.Join(dir, "kb")
	if e := os.MkdirAll(root, 0700); e != nil {
		t.Fatal(e)
	}
	cfg := config{Root: root, DataDir: filepath.Join(dir, "2002_v2"), UID: "1001", Version: "2", Minutes: 10, Token: "tok"}
	if e := os.MkdirAll(filepath.Join(cfg.DataDir, "DBFiles"), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(cfg.DataDir, "DBFiles", "dingtalk.db"), []byte("x"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := saveConfig(&cfg); e != nil {
		t.Fatal(e)
	}
	db, e := openStore(root)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	r, e := os.OpenRoot(root)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	h := webHandler(r, db, "1001")

	get := httptest.NewRequest("GET", "http://127.0.0.1/api/admin", nil)
	get.Host = "127.0.0.1:52745"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, get)
	if w.Code != 200 {
		t.Fatalf("GET /api/admin = %d: %s", w.Code, w.Body.String())
	}
	var view adminSnapshot
	if e = json.Unmarshal(w.Body.Bytes(), &view); e != nil {
		t.Fatal(e)
	}
	if view.Config.UID != "1001" || view.Status.Running {
		t.Fatalf("管理信息错误: %+v", view)
	}

	mreq := httptest.NewRequest("GET", "http://127.0.0.1/api/admin/metrics", nil)
	mreq.Host = "127.0.0.1:52745"
	w = httptest.NewRecorder()
	h.ServeHTTP(w, mreq)
	if w.Code != 200 {
		t.Fatalf("GET /api/admin/metrics = %d: %s", w.Code, w.Body.String())
	}
	var metrics adminMetrics
	if e = json.Unmarshal(w.Body.Bytes(), &metrics); e != nil {
		t.Fatal(e)
	}
	if metrics.Process.Count < 1 || metrics.Process.MemBytes <= 0 || metrics.Disk.Total < 0 {
		t.Fatalf("指标数据异常: %+v", metrics)
	}

	noType := httptest.NewRequest("POST", "http://127.0.0.1/api/admin/config", strings.NewReader(`{}`))
	noType.Host = "127.0.0.1:52745"
	w = httptest.NewRecorder()
	h.ServeHTTP(w, noType)
	if w.Code != 415 {
		t.Fatalf("缺少 JSON Content-Type 应返回 415，实际 %d", w.Code)
	}

	badOrigin := httptest.NewRequest("POST", "http://127.0.0.1/api/admin/config", strings.NewReader(`{}`))
	badOrigin.Host = "127.0.0.1:52745"
	badOrigin.Header.Set("Content-Type", "application/json")
	badOrigin.Header.Set("Origin", "http://evil.example")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, badOrigin)
	if w.Code != 403 {
		t.Fatalf("跨站 Origin 应返回 403，实际 %d", w.Code)
	}

	body, _ := json.Marshal(adminSettings{Root: filepath.Join(dir, "kb2"), DataDir: filepath.Join(dir, "dt2"), UID: "2002", Version: "2", Minutes: 5})
	save := httptest.NewRequest("POST", "http://127.0.0.1/api/admin/config", bytes.NewReader(body))
	save.Host = "127.0.0.1:52745"
	save.Header.Set("Content-Type", "application/json")
	save.Header.Set("Origin", "http://127.0.0.1:52745")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, save)
	if w.Code != 200 {
		t.Fatalf("保存配置失败 %d: %s", w.Code, w.Body.String())
	}
	got, e := loadConfig()
	if e != nil {
		t.Fatal(e)
	}
	if got.UID != "2002" || got.Version != "2" || got.Minutes != 5 || got.Token != "tok" {
		t.Fatalf("配置未正确保存: %+v", got)
	}

	bad := httptest.NewRequest("POST", "http://127.0.0.1/api/admin/action", strings.NewReader(`{"action":"nope"}`))
	bad.Host = "127.0.0.1:52745"
	bad.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, bad)
	if w.Code != 400 {
		t.Fatalf("未知操作应返回 400，实际 %d", w.Code)
	}
}

func TestWebLocalAccessAndPagination(t *testing.T) {
	dir := t.TempDir()
	db, e := openStore(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	_, e = db.Exec(`INSERT INTO conversations(id,name,kind,latest) VALUES('c','Alice','单聊',2)`)
	if e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 120; i++ {
		_, e = db.Exec(`INSERT INTO messages(key,conversation_id,sender,timestamp,body) VALUES(?,?,?,?,?)`, fmt.Sprintf("%03d", i), "c", "Alice", 100, "hello")
		if e != nil {
			t.Fatal(e)
		}
	}
	root, e := os.OpenRoot(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	h := webHandler(root, db, "1001")
	request := func(target, host string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", target, nil)
		r.Host = host
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := request("http://127.0.0.1:123/api/conversations", "evil:123"); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if e = os.MkdirAll(filepath.Join(dir, "avatars"), 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(dir, "avatars", "u.png"), []byte("png"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec(`INSERT INTO avatars(uid,local_path) VALUES('u','avatars/u.png')`); e != nil {
		t.Fatal(e)
	}
	if w := request("http://127.0.0.1:123/api/avatar?id=u", "127.0.0.1:123"); w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "image/") {
		t.Fatalf("头像接口异常: %d %s", w.Code, w.Header().Get("Content-Type"))
	}
	if w := request("http://127.0.0.1:123/api/asset?id=../../dingkb.db", "127.0.0.1:123"); w.Code != 404 {
		t.Fatal(w.Code)
	}
	seen := map[string]bool{}
	cursor := ""
	for {
		page, e := sqlMessages(db, "c", cursor, "", 50)
		if e != nil {
			t.Fatal(e)
		}
		for _, m := range page.Messages {
			if seen[m.Key] {
				t.Fatal("重复消息")
			}
			seen[m.Key] = true
		}
		if page.Next == "" {
			break
		}
		cursor = page.Next
	}
	if len(seen) != 120 {
		t.Fatalf("消息丢失：%d", len(seen))
	}
}
func TestSearchMessagesAndWildcards(t *testing.T) {
	db, e := openStore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	for _, q := range []string{`INSERT INTO conversations(id,name,kind) VALUES('c','项目组','群聊')`, `INSERT INTO messages(key,conversation_id,sender,timestamp,body) VALUES('1','c','甲',1,'今天进度 100%')`} {
		if _, e = db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	// 左侧会话搜索仅匹配会话名（群组/人名），不匹配消息正文
	if got, e := sqlConversations(db, "", "项目"); e != nil || len(got) != 1 {
		t.Fatalf("按会话名搜索失败: %+v %v", got, e)
	}
	for _, q := range []string{"进度", "100%", "不存在"} {
		if got, e := sqlConversations(db, "", q); e != nil || len(got) != 0 {
			t.Fatalf("左侧会话搜索不应匹配正文 %q: %+v %v", q, got, e)
		}
	}
	// 全局搜索按会话聚合匹配消息正文（含通配符转义），单条匹配携带 FirstKey 以便直达跳转
	for _, q := range []string{"进度", "今天进", "100%"} {
		res, e := sqlGlobalSearch(db, "", q, 20)
		if e != nil || len(res.Groups) != 1 || res.Groups[0].ConversationID != "c" || res.Groups[0].MatchCount != 1 || res.Groups[0].FirstKey != "1" {
			t.Fatalf("全局搜索正文失败 %q: %+v %v", q, res, e)
		}
	}
	if res, e := sqlGlobalSearch(db, "", "项目", 20); e != nil || len(res.Conversations) != 1 || res.Conversations[0].ID != "c" {
		t.Fatalf("全局搜索会话名失败: %+v %v", res, e)
	}
	if res, e := sqlGlobalSearch(db, "", "不存在", 20); e != nil || len(res.Conversations) != 0 || len(res.Groups) != 0 {
		t.Fatalf("不应匹配: %+v %v", res, e)
	}
}
func TestSQLMessageSearchAndAround(t *testing.T) {
	db, e := openStore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	if _, e = db.Exec(`INSERT INTO conversations(id,name,kind) VALUES('c','项目组','群聊')`); e != nil {
		t.Fatal(e)
	}
	for i := 1; i <= 5; i++ {
		if _, e = db.Exec(`INSERT INTO messages(key,conversation_id,sender,timestamp,body) VALUES(?,?,?,?,?)`,
			fmt.Sprintf("m%d", i), "c", "甲", i, fmt.Sprintf("第 %d 条 进度", i)); e != nil {
			t.Fatal(e)
		}
	}
	page, e := sqlMessages(db, "c", "", "m3", 2)
	if e != nil {
		t.Fatal(e)
	}
	if len(page.Messages) != 2 || page.Messages[0].Key != "m3" || page.Messages[1].Key != "m2" {
		t.Fatalf("定位消息分页错误: %+v", page.Messages)
	}
	if page.Next == "" {
		t.Fatal("定位消息后应能继续向上加载")
	}
	// limit >= 4 时 around 应同时返回定位消息上下两侧上下文，保证页面能居中滚动
	aroundPage, e := sqlMessages(db, "c", "", "m3", 5)
	if e != nil {
		t.Fatal(e)
	}
	if len(aroundPage.Messages) != 5 || aroundPage.Messages[0].Key != "m5" || aroundPage.Messages[2].Key != "m3" || aroundPage.Messages[4].Key != "m1" {
		t.Fatalf("around 上下文窗口错误: %+v", aroundPage.Messages)
	}
	got, e := sqlSearchMessages(db, "c", "进度", 10)
	if e != nil {
		t.Fatal(e)
	}
	if len(got) != 5 || got[0].Key != "m1" || got[4].Key != "m5" {
		t.Fatalf("会话内搜索错误: %+v", got)
	}
	if got, e = sqlSearchMessages(db, "c", "", 10); e != nil || len(got) != 0 {
		t.Fatalf("空关键词不应匹配: %v %v", got, e)
	}
}

func TestFTSAvailability(t *testing.T) {
	db, e := openStore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	if _, e = db.Exec(`CREATE VIRTUAL TABLE fts_test USING fts5(body, tokenize='trigram')`); e != nil {
		t.Fatal(e)
	}
}

func TestSearchByGroupAndSenderName(t *testing.T) {
	db, e := openStore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	for _, s := range []struct {
		q    string
		args []any
	}{
		{`INSERT INTO conversations(id,name,kind,latest) VALUES(?,?,?,?)`, []any{"dm1", "张三", "单聊", 100}},
		{`INSERT INTO conversations(id,name,kind,latest) VALUES(?,?,?,?)`, []any{"grp1", "示例项目群", "群聊", 200}},
		{`INSERT INTO conversations(id,name,kind,latest) VALUES(?,?,?,?)`, []any{"dm2", "李四", "单聊", 300}},
		{`INSERT INTO messages(key,conversation_id,sender,timestamp,body) VALUES(?,?,?,?,?)`, []any{"k1", "dm1", "张三", 100, "你好"}},
		{`INSERT INTO messages(key,conversation_id,sender,timestamp,body) VALUES(?,?,?,?,?)`, []any{"k2", "grp1", "张三(小张)", 200, "今天任务完成"}},
		{`INSERT INTO messages(key,conversation_id,sender,timestamp,body) VALUES(?,?,?,?,?)`, []any{"k3", "dm2", "李四", 300, "待会找张三确认一下"}},
	} {
		if _, e = db.Exec(s.q, s.args...); e != nil {
			t.Fatal(e)
		}
	}
	// 左侧会话搜索只按人名/群名匹配：搜“张三”只返回单聊会话 dm1，不带出群聊发言或正文提及
	got, e := sqlConversations(db, "", "张三")
	if e != nil {
		t.Fatal(e)
	}
	if len(got) != 1 || got[0].ID != "dm1" {
		t.Fatalf("按人名搜索会话结果异常: %+v", got)
	}
	// 搜群名
	got, e = sqlConversations(db, "", "示例项目")
	if e != nil {
		t.Fatal(e)
	}
	if len(got) != 1 || got[0].ID != "grp1" {
		t.Fatalf("按群名搜索异常: %+v", got)
	}
	// 全局搜索：同时匹配会话名（dm1）与按会话分组的聊天记录；并验证多条匹配的会话详情接口
	if _, e = db.Exec(`INSERT INTO messages(key,conversation_id,sender,timestamp,body) VALUES(?,?,?,?,?)`, "k2b", "grp1", "张三(小张)", 250, "第二条群聊发言"); e != nil {
		t.Fatal(e)
	}
	globalRes, e := sqlGlobalSearch(db, "", "张三", 20)
	if e != nil {
		t.Fatal(e)
	}
	if len(globalRes.Conversations) != 1 || globalRes.Conversations[0].ID != "dm1" {
		t.Fatalf("全局搜索会话结果异常: %+v", globalRes.Conversations)
	}
	if len(globalRes.Groups) != 3 {
		t.Fatalf("全局搜索按会话分组数异常: %+v", globalRes.Groups)
	}
	var grpMatch, dmMatch globalSearchGroup
	for _, g := range globalRes.Groups {
		if g.ConversationID == "grp1" {
			grpMatch = g
		}
		if g.ConversationID == "dm1" {
			dmMatch = g
		}
	}
	if dmMatch.MatchCount != 1 || dmMatch.FirstKey != "k1" {
		t.Fatalf("单条匹配应返回 FirstKey=k1: %+v", dmMatch)
	}
	if grpMatch.MatchCount != 2 {
		t.Fatalf("grp1 应聚合为 2 条匹配: %+v", grpMatch)
	}
	detailMsgs, e := sqlGlobalSearchConversationMessages(db, "grp1", "张三", 20)
	if e != nil || len(detailMsgs) != 2 || detailMsgs[0].Key != "k2b" || detailMsgs[1].Key != "k2" {
		t.Fatalf("多条匹配展开详情异常: %+v %v", detailMsgs, e)
	}
	// 会话内按发送人搜索
	matches, e := sqlSearchMessages(db, "grp1", "张三", 10)
	if e != nil || len(matches) != 2 || matches[0].Key != "k2" || matches[1].Key != "k2b" {
		t.Fatalf("会话内按发送人搜索失败: %+v %v", matches, e)
	}
	// 传入当前登录账号 UID 时，搜索自己名字不应把无关单聊带出来
	if _, e = db.Exec(`INSERT INTO conversations(id,name,kind,latest) VALUES(?,?,?,?)`, "dm3", "系统通知", "单聊", 400); e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec(`INSERT INTO messages(key,conversation_id,sender,sender_id,timestamp,body) VALUES(?,?,?,?,?,?)`, "k4", "dm3", "张三", "999", 400, "知道了"); e != nil {
		t.Fatal(e)
	}
	got, e = sqlConversations(db, "999", "张三")
	if e != nil {
		t.Fatal(e)
	}
	for _, c := range got {
		if c.ID == "dm3" {
			t.Fatalf("搜索自己名字不应匹配无关单聊 dm3: %+v", got)
		}
	}
}

func TestPreviewBody(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "引用回复仅保留回复正文",
			in:   "> ###### 张三\n> ![FromImage](https://example.com/a.jpg)\n\n---\n#### @张三 你空了看下",
			want: "@张三 你空了看下",
		},
		{
			name: "卡片标题与加粗去标签",
			in:   "# <font color=#00cc33>demo-service-成功</font>  \n---  \n**服务名:** demo",
			want: "demo-service-成功 服务名: demo",
		},
		{
			name: "知识库通知链接保留标题",
			in:   "张三 在群知识库中更新了文档 [需求池](https://example.com/doc)",
			want: "张三 在群知识库中更新了文档 需求池",
		},
		{
			name: "纯引用消息去掉尖括号与标题号",
			in:   "> ###### 张三\n> 原始消息",
			want: "张三 原始消息",
		},
	}
	for _, tc := range cases {
		if got := previewText(previewBody(tc.in)); got != tc.want {
			t.Fatalf("%s: 期望 %q，实际 %q", tc.name, tc.want, got)
		}
	}
}

func TestWebStaticAssetsServed(t *testing.T) {
	dir := t.TempDir()
	db, e := openStore(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	r, e := os.OpenRoot(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	h := webHandler(r, db, "1001")

	htmlBytes, e := webFiles.ReadFile("web/index.html")
	if e != nil {
		t.Fatal(e)
	}
	html := string(htmlBytes)
	for _, asset := range []string{"/app.js", "/admin.js", "/markdown.js", "/service_docs.js", "/theme.js", "/style.css", "/favicon.svg"} {
		if !strings.Contains(html, asset) {
			t.Fatalf("index.html 未引用静态资源 %s", asset)
		}
		req := httptest.NewRequest("GET", "http://127.0.0.1"+asset, nil)
		req.Host = "127.0.0.1:52745"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 200 || w.Body.Len() == 0 {
			t.Fatalf("GET %s = %d (len=%d)", asset, w.Code, w.Body.Len())
		}
	}
}

func TestConversationOrderByPreviewTime(t *testing.T) {
	db, err := openStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, query := range []string{
		`INSERT INTO conversations(id,name,kind,latest) VALUES('a','team A','group',9000),('b','team B','group',1000),('c','team C','group',9999)`,
		`INSERT INTO messages(key,conversation_id,sender,timestamp,body) VALUES('1','a','A',2000,'old'),('2','b','B',3000,'new')`,
	} {
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{"", "team"} {
		got, err := sqlConversations(db, "", q)
		if err != nil || len(got) != 3 || got[0].ID != "b" || got[1].ID != "a" || got[2].Latest != "" {
			t.Fatalf("query %q: %+v, %v", q, got, err)
		}
	}
}

func TestStoredCallDuration(t *testing.T) {
	db, err := openStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`INSERT INTO conversations(id,name,kind) VALUES('c','测试','单聊')`,
		`INSERT INTO messages(key,conversation_id,sender,timestamp,body,content_type) VALUES('m','c','甲',1,'[通话记录]',1101)`,
		`INSERT INTO message_source VALUES('m','{"attachments":[{"extension":"{\"type\":\"1\",\"duration\":\"189\"}"}]}','[]')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	page, err := sqlMessages(db, "c", "", "", 10)
	if err != nil || len(page.Messages) != 1 || page.Messages[0].Body != "[视频通话] 通话时长 03:09" {
		t.Fatalf("%+v %v", page, err)
	}
	if got := messageText(1101, `{"attachments":[{"extension":{"type":0,"duration":3610}}]}`); got != "[语音通话] 通话时长 01:00:10" {
		t.Fatal(got)
	}
}

func TestOnlineDocumentLinks(t *testing.T) {
	const link = "https://alidocs.dingtalk.com/i/nodes/abc?a=1&b=2"
	for _, raw := range []string{
		`{"attachments":[{"extension":{"searchDesc":"项目 需求 ` + link + `"}}]}`,
		`{"attachments":[{"extension":"{\"searchDesc\":\"项目 需求 ` + link + `\"}"}]}`,
	} {
		if title, got := cardLinkDetails(raw, 2950); got != link || title != "项目 需求" {
			t.Fatal(title, got)
		}
	}
	for _, bad := range []string{"https://alidocs.dingtalk.com.example.org/x", "javascript:alert(1)", "https://evil@alidocs.dingtalk.com/x"} {
		if _, got := cardLinkDetails(`{"attachments":[{"extension":{"searchDesc":"标题 `+bad+`"}}]}`, 2950); got != "" {
			t.Fatal(got)
		}
	}
}
