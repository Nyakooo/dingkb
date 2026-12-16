package main

import (
	"testing"
)

func TestMatchesNameQueryPinyin(t *testing.T) {
	cases := []struct {
		name  string
		query string
		want  bool
	}{
		{"张三", "zhAngsan", true},
		{"张三", "zhang san", true},
		{"张三", "ZHANGS", true},
		{"张三", "zs", true},
		{"张三", "ZS", true},
		{"张三", "zhang三", true},
		{"张三", "z三", true},
		{"张三", "lisi", false},
		{"示例项目群", "shilixiangmu", true},
		{"示例项目群", "SLXMQ", true},
		{"示例项目群", "xiangmu", true},
		{"示例项目群", "xmq", true},
		{"重庆研发群", "chongqing", true},
		{"重庆研发群", "cqyfq", true},
		{"前端H5讨论群", "h5taolun", true},
		{"前端H5讨论群", "QDH5", true},
		{"前端H5讨论群", "后端", false},
	}
	for _, tc := range cases {
		if got := matchesNameQuery(tc.name, tc.query); got != tc.want {
			t.Errorf("matchesNameQuery(%q, %q) = %v, want %v", tc.name, tc.query, got, tc.want)
		}
	}
}

func TestPinyinSearchConversationsAndGlobal(t *testing.T) {
	root := t.TempDir()
	db, err := openStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	stmts := []string{
		`INSERT INTO conversations(id,name,kind,latest) VALUES('100000001:100000002','张三','单聊',1733014800000)`,
		`INSERT INTO conversations(id,name,kind,latest) VALUES('g1','示例研发群','群聊',1733014860000)`,
		`INSERT INTO conversations(id,name,kind,latest) VALUES('100000001:100000003','李四','单聊',1733014810000)`,
		`INSERT INTO messages(key,conversation_id,sender,sender_id,timestamp,body,content_type) VALUES('m1','100000001:100000002','张三','100000002',1733014800000,'你好',1)`,
		`INSERT INTO messages(key,conversation_id,sender,sender_id,timestamp,body,content_type) VALUES('m2','g1','张三','100000002',1733014860000,'今天发布新版本',1)`,
		`INSERT INTO messages(key,conversation_id,sender,sender_id,timestamp,body,content_type) VALUES('m3','100000001:100000003','李四','100000003',1733014810000,'收到',1)`,
	}
	for _, q := range stmts {
		if _, err = db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}

	// 左上角会话搜索：人名全拼（大小写混输）与群名首字母。
	convs, err := sqlConversations(db, "100000001", "zhAngsan")
	if err != nil {
		t.Fatal(err)
	}
	if len(convs) != 1 || convs[0].Name != "张三" {
		t.Fatalf("人名拼音搜索异常: %+v", convs)
	}

	groupConvs, err := sqlConversations(db, "100000001", "slyfq")
	if err != nil {
		t.Fatal(err)
	}
	if len(groupConvs) != 1 || groupConvs[0].Name != "示例研发群" {
		t.Fatalf("群名首字母搜索异常: %+v", groupConvs)
	}

	// 全局搜索：搜 zhAngsan 既能命中单聊会话，也能命中张三在群聊里的发言。
	gs, err := sqlGlobalSearch(db, "100000001", "zhAngsan", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(gs.Conversations) != 1 || gs.Conversations[0].Name != "张三" {
		t.Fatalf("全局搜索会话命中异常: %+v", gs.Conversations)
	}
	if len(gs.Groups) != 2 {
		t.Fatalf("全局搜索应命中单聊与群聊中张三的发言，实际=%+v", gs.Groups)
	}

	// 全局搜索详情：在群聊 g1 中按拼音搜发送人 zhAngsan 应返回张三的消息。
	detail, err := sqlGlobalSearchConversationMessages(db, "g1", "zhAngsan", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail) != 1 || detail[0].Key != "m2" || detail[0].Sender != "张三" {
		t.Fatalf("全局搜索会话详情拼音匹配发送人异常: %+v", detail)
	}
}
