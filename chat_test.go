package main

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestSystemNoticeMarkdown(t *testing.T) {
	md := "张三 在群知识库中更新了文档 [示例需求文档](https://alidocs.dingtalk.com/i/nodes/abc)"
	inner, _ := json.Marshal(map[string]any{"type": 1204, "extension": map[string]any{"markdown": md}})
	att, _ := json.Marshal([]any{string(inner)})
	if !systemNotice(`{"BIType":"wiki_feeds_notify"}`) {
		t.Fatal("未识别为系统通知")
	}
	if !systemNotice(`{"msgSrcBizId":"doc.groupwiki.notification"}`) {
		t.Fatal("未识别 msgSrcBizId 系统通知")
	}
	if systemNotice(`{"BIType":"text"}`) {
		t.Fatal("普通消息被误判为系统通知")
	}
	if got := noticeMarkdown(string(att)); got != md {
		t.Fatalf("通知卡片解析错误: %q", got)
	}
}

func TestSelfOnlyNotice(t *testing.T) {
	text := "已为对方开通仅可查看权限，文档卡片上可修改（此消息仅你可见）"
	if !selfOnlyNotice(text, "100000001", "100000001") {
		t.Fatal("漏判仅自己可见的系统提示")
	}
	if selfOnlyNotice(text, "100000002", "100000001") {
		t.Fatal("他人消息被误判为系统提示")
	}
	if selfOnlyNotice("普通聊天内容", "100000001", "100000001") {
		t.Fatal("普通消息被误判为系统提示")
	}
	if !selfOnlyNotice(text, "100000001", "") {
		t.Fatal("导出模式应识别仅自己可见提示")
	}
}

func TestMessageTextTemplates(t *testing.T) {
	marshal := func(v any) string {
		b, e := json.Marshal(v)
		if e != nil {
			t.Fatal(e)
		}
		return string(b)
	}
	ext := func(m map[string]any) string {
		return marshal(map[string]any{"attachments": []any{map[string]any{"extension": m}}})
	}
	extString := func(m map[string]any) string {
		return marshal(map[string]any{"attachments": []any{map[string]any{"extension": marshal(m)}}})
	}
	cases := []struct {
		name string
		kind int
		raw  string
		want string
	}{
		{"模板通知", 2950, extString(map[string]any{"LastMessageI18n": marshal(map[string]string{"zh_CN": "审批通过", "en_US": "Approved"})}), "审批通过"},
		{"模板换行", 2950, extString(map[string]any{"LastMessageI18n": marshal(map[string]string{"zh_CN": "第一行<br>第二行<br/>第三行"})}), "第一行\n第二行\n第三行"},
		{"富文本换行", 1200, ext(map[string]any{"markdown": "**标题**<br>正文<br/>尾行"}), "**标题**\n正文\n尾行"},
		{"分享链接卡片", 102, marshal(map[string]any{"attachments": []any{map[string]any{"url": "https://example.com/app", "extension": marshal(map[string]any{"title": "分享链接"})}}}), "[分享链接](https://example.com/app)"},
		{"日程卡片", 2900, ext(map[string]any{"LastMessageI18n": map[string]any{"en_US": "[Calendar]"}}), "[Calendar]"},
		{"文件", 500, ext(map[string]any{"f_name": "报告.zip"}), "[文件] 报告.zip"},
		{"文件夹", 503, ext(map[string]any{"f_name": "资料"}), "[文件夹] 资料"},
		{"名片", 600, ext(map[string]any{"name": "李四"}), "[名片] 李四"},
		{"DING", 1600, ext(map[string]any{"dingContent": "风险预警"}), "[DING] 风险预警"},
		{"视频", 202, ext(map[string]any{"duration": "41", "fileType": "mp4"}), "[视频] 41秒"},
		{"普通文本", 1, marshal(map[string]any{"text": "你好"}), "你好"},
		{"标题回退", 9999, ext(map[string]any{"title": "标题"}), "标题"},
	}
	for _, c := range cases {
		if got := messageText(c.kind, c.raw); got != c.want {
			t.Fatalf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}

func TestMessageTextCardFallback(t *testing.T) {
	if got := messageText(2950, `{"attachments":[{"extension":"{\"cardInstanceId\":\"1\"}"}]}`, `{"msgNotifyCategory":"work"}`); got != "[钉钉工作通知]" {
		t.Fatalf("工作通知卡片文案错误: %q", got)
	}
	if got := messageText(2950, `{"attachments":[{"extension":"{\"cardInstanceId\":\"1\"}"}]}`, ``); got != "[卡片消息]" {
		t.Fatalf("卡片消息文案错误: %q", got)
	}
	if got := messageText(2950, `{"attachments":[{"extension":"{\"LastMessageI18n\":\"{\\\"zh_CN\\\":\\\"[示例云文档] 需求池\\\"}\"}"}]}`); got != "[示例云文档] 需求池" {
		t.Fatalf("文档卡片文案错误: %q", got)
	}
}

func TestChatStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chat.db")
	db, e := sql.Open("sqlite", path)
	if e != nil {
		t.Fatal(e)
	}
	for _, q := range []string{`CREATE TABLE tbconversation (cid TEXT,title TEXT,type INTEGER,memberCount INTEGER,lastModify INTEGER,top INTEGER,status INTEGER)`, `CREATE TABLE tbmsg_000 (mid INTEGER,cid TEXT,senderId INTEGER,contentType INTEGER,content TEXT,attachments TEXT,createdAt INTEGER,recallStatus INTEGER)`, `CREATE TABLE tbmsg_001 (mid INTEGER,cid TEXT,senderId INTEGER,contentType INTEGER,content TEXT,attachments TEXT,createdAt INTEGER,recallStatus INTEGER)`, `INSERT INTO tbconversation VALUES ('a','项目组',2,3,100,0,1)`, `INSERT INTO tbmsg_000 VALUES (1,'a',7,1,'{"text":"项目进度"}','',100,0)`, `INSERT INTO tbmsg_001 VALUES (2,'a',7,1,'{"text":"今天完成"}','',200,0)`, `INSERT INTO tbmsg_001 VALUES (3,'a',7,1,'{"text":"已撤回"}','',300,1)`} {
		if _, e = db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	db.Close()
	s, e := openChatDB(path)
	if e != nil {
		t.Fatal(e)
	}
	defer s.db.Close()
	c, n, e := s.conversations(10, 0, "项目")
	if e != nil || n != 1 || len(c) != 1 {
		t.Fatalf("%v %d %v", c, n, e)
	}
	m, n, e := s.messages("a", "", 10, 0, 0, 0)
	if e != nil || n != 2 || m[0].Text != "项目进度" || m[1].Text != "今天完成" {
		t.Fatalf("%v %d %v", m, n, e)
	}
	m, n, e = s.messages("", "进度", 10, 0, 0, 0)
	if e != nil || n != 1 || m[0].Text != "项目进度" {
		t.Fatalf("%v %d %v", m, n, e)
	}
}

func TestRealDatabase(t *testing.T) {
	path := os.Getenv("DINGKB_TEST_DB")
	if path == "" {
		t.Skip("DINGKB_TEST_DB not set")
	}
	s, e := openChatDB(path)
	if e != nil {
		t.Fatal(e)
	}
	defer s.db.Close()
	_, n, e := s.conversations(1, 0, "")
	if e != nil {
		t.Fatal(e)
	}
	if n == 0 {
		t.Skip("no conversations")
	}
	_, e = readItems(s)
	if e != nil {
		t.Fatal(e)
	}
}
func TestRobotMarkdownFragments(t *testing.T) {
	raw := `{"attachments":[{"extension":"{\"markdown\":\"**告警**<br>第一行\"}"},{"extension":{"markdown":"第二段"}}]}`
	if got := messageText(1200, raw); got != "**告警**\n第一行\n\n第二段" {
		t.Fatalf("机器人消息解析错误: %q", got)
	}
}
