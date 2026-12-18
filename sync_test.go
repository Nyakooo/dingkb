package main

import (
	"database/sql"
	"testing"
)

func changeSource(t testing.TB, s *chatStore, query string) {
	t.Helper()
	var path string
	if err := s.db.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(query); err != nil {
		t.Fatal(err)
	}
}

func runSync(t testing.TB, c config, s *chatStore, want int) {
	t.Helper()
	n, err := syncSQLite(t.Context(), c, s, nil)
	if err != nil || n != want {
		t.Fatalf("sync added %d, want %d, err %v", n, want, err)
	}
}

func TestSyncRename(t *testing.T) {
	for _, tc := range []struct{ name, sql string }{
		{"no_new_messages", "UPDATE tbconversation SET title='新群名'"},
		{"all_recalled", "UPDATE tbconversation SET title='新群名'; UPDATE tbmsg_000 SET recallStatus=1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := fixture(t)
			c := config{Root: t.TempDir(), DataDir: t.TempDir()}
			runSync(t, c, s, 1)
			changeSource(t, s, tc.sql)
			runSync(t, c, s, 0)
			db, err := openStore(c.Root)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			var name string
			if err = db.QueryRow("SELECT name FROM conversations WHERE id='chat'").Scan(&name); err != nil || name != "新群名" {
				t.Fatalf("name=%s err=%v", name, err)
			}
		})
	}
}

const addHistory = `WITH RECURSIVE seq(i) AS (VALUES(2) UNION ALL SELECT i+1 FROM seq WHERE i<10000)
 INSERT INTO tbmsg_000 SELECT i,i+100,'chat',7,1,'{"text":"历史文本消息 '||i||'"}','','',1733014800000+i,0 FROM seq`

func BenchmarkSyncHistory(b *testing.B) {
	s := fixture(b)
	c := config{Root: b.TempDir(), DataDir: b.TempDir()}
	changeSource(b, s, addHistory)
	runSync(b, c, s, 10000)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		runSync(b, c, s, 0)
	}
}

func TestSyncAcrossBatches(t *testing.T) {
	s := fixture(t)
	c := config{Root: t.TempDir(), DataDir: t.TempDir()}
	changeSource(t, s, `WITH RECURSIVE seq(i) AS (VALUES(2) UNION ALL SELECT i+1 FROM seq WHERE i<=1000)
 INSERT INTO tbmsg_000 SELECT i,i+100,'chat',7,1,'{"text":"新消息"}','','',1733014800000+i,0 FROM seq;
 ALTER TABLE tbmsg_000 ADD COLUMN atIds TEXT;
 UPDATE tbmsg_000 SET extension='{"sourceMessageId":"101"}', atIds='{"10000001":"李四"}' WHERE primaryKey=1001`)
	runSync(t, c, s, 1001)
	changeSource(t, s, `UPDATE tbmsg_000 SET extension='', content='{"text":"已编辑 @10000001"}' WHERE primaryKey=1`)
	runSync(t, c, s, 0)
	db, err := openStore(c.Root)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var body, reactions, reply string
	if err = db.QueryRow("SELECT body,reactions FROM messages WHERE key='chat:1'").Scan(&body, &reactions); err != nil || body != "已编辑 @李四" || reactions != "" {
		t.Fatalf("body=%q reactions=%q err=%v", body, reactions, err)
	}
	if err = db.QueryRow("SELECT reply_to FROM messages WHERE key='chat:1001'").Scan(&reply); err != nil || reply != "chat:1" {
		t.Fatalf("reply=%q err=%v", reply, err)
	}
}

func TestSyncEditedFlag(t *testing.T) {
	s := fixture(t)
	c := config{Root: t.TempDir(), DataDir: t.TempDir()}
	runSync(t, c, s, 1)
	for _, edited := range []bool{false, true} {
		if edited {
			changeSource(t, s, `UPDATE tbmsg_000 SET extension='{"editCount":"1","editTime":1797390244982}'`)
			runSync(t, c, s, 0)
		}
		db, err := openStore(c.Root)
		if err != nil {
			t.Fatal(err)
		}
		page, err := sqlMessages(db, "chat", "", "", 10)
		db.Close()
		if err != nil || len(page.Messages) != 1 || page.Messages[0].Edited != edited {
			t.Fatalf("edited=%v page=%+v err=%v", edited, page, err)
		}
	}
}

func TestSyncIncrementalSkipsOldHistory(t *testing.T) {
	s := fixture(t)
	c := config{Root: t.TempDir(), DataDir: t.TempDir()}
	// 初始有 1 条 10 天前的旧消息和 1 条当前消息。
	const tenDaysMs int64 = 10 * 24 * 3600 * 1000
	changeSource(t, s, `UPDATE tbmsg_000 SET createdAt=1733014800000 WHERE primaryKey=1;
		INSERT INTO tbmsg_000 VALUES (2,102,'chat',7,1,'{"text":"最新消息"}','','',1733014800000+864000000,0)`)
	runSync(t, c, s, 2)

	// 往后新增 1 条消息；增量同步应只增量扫描 3 天窗口内消息并写入新增的 1 条，且保留历史消息不丢失。
	changeSource(t, s, `INSERT INTO tbmsg_000 VALUES (3,103,'chat',7,1,'{"text":"增量新消息"}','','',1733014800000+864001000,0)`)
	_ = tenDaysMs
	runSync(t, c, s, 1)

	db, err := openStore(c.Root)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var total int
	if err = db.QueryRow(`SELECT COUNT(*) FROM messages`).Scan(&total); err != nil || total != 3 {
		t.Fatalf("增量同步后总消息数应为 3，实际=%d err=%v", total, err)
	}
}

func TestSyncBackfillsOlderHistory(t *testing.T) {
	s := fixture(t)
	c := config{Root: t.TempDir(), DataDir: t.TempDir()}
	// 初始状态：旧群仅有 1 条 30 天前的消息，活跃群有 1 条当前消息。
	changeSource(t, s, `INSERT INTO tbconversation VALUES ('old_chat','旧项目群',2,5,1733014800000,0,1);
		UPDATE tbmsg_000 SET createdAt=1735606800000 WHERE primaryKey=1;
		INSERT INTO tbmsg_000 VALUES (2,202,'old_chat',7,1,'{"text":"旧群最后一条"}','','',1733014800000,0)`)
	runSync(t, c, s, 2)

	// 模拟在钉钉里上拉旧群加载出更早的历史消息，以及一个全新的历史会话。
	changeSource(t, s, `INSERT INTO tbconversation VALUES ('older_only','更早会话',2,3,1733014700000,0,1);
		INSERT INTO tbmsg_000 VALUES (3,200,'old_chat',7,1,'{"text":"更早历史一"}','','',1733014700000,0);
		INSERT INTO tbmsg_000 VALUES (4,201,'old_chat',7,1,'{"text":"更早历史二"}','','{"sourceMessageId":"200"}',1733014750000,0);
		INSERT INTO tbmsg_000 VALUES (5,300,'older_only',7,1,'{"text":"新发现历史会话"}','','',1733014600000,0)`)
	runSync(t, c, s, 3)

	// 再次同步无变化时不应重复写入。
	runSync(t, c, s, 0)

	// 模拟旧群中 1 条历史消息被撤回的同时又上拉出 1 条更早消息（条数不变，但最早时间前移）。
	changeSource(t, s, `UPDATE tbmsg_000 SET recallStatus=1 WHERE primaryKey=2;
		INSERT INTO tbmsg_000 VALUES (6,199,'old_chat',7,1,'{"text":"最早历史"}','','',1733014650000,0)`)
	runSync(t, c, s, 1)
	runSync(t, c, s, 0)

	db, err := openStore(c.Root)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var oldCount, newerCount int
	if err = db.QueryRow(`SELECT COUNT(*) FROM messages WHERE conversation_id='old_chat'`).Scan(&oldCount); err != nil || oldCount != 4 {
		t.Fatalf("old_chat count=%d want=4 err=%v", oldCount, err)
	}
	if err = db.QueryRow(`SELECT COUNT(*) FROM messages WHERE conversation_id='older_only'`).Scan(&newerCount); err != nil || newerCount != 1 {
		t.Fatalf("older_only count=%d want=1 err=%v", newerCount, err)
	}
	var reply string
	if err = db.QueryRow(`SELECT reply_to FROM messages WHERE key='old_chat:4'`).Scan(&reply); err != nil || reply != "old_chat:3" {
		t.Fatalf("reply_to=%q want=old_chat:3 err=%v", reply, err)
	}
}

func TestSyncPrimaryKeyChangeNoDuplicate(t *testing.T) {
	s := fixture(t)
	c := config{Root: t.TempDir(), DataDir: t.TempDir()}
	changeSource(t, s, `INSERT INTO tbmsg_000 VALUES (2,102,'chat',7,1,'{"text":"回复消息"}','','{"sourceMessageId":"101"}',1733014801000,0)`)
	runSync(t, c, s, 2)

	// 模拟钉钉漫游重拉/分表重建：同一条 mid=101 删除旧 primaryKey=1，以新 primaryKey=999 重新写入。
	changeSource(t, s, `DELETE FROM tbmsg_000 WHERE primaryKey=1;
		INSERT INTO tbmsg_000 VALUES (999,101,'chat',7,1,'{"text":"消息一"}','','',1733014800000,0)`)
	runSync(t, c, s, 0)

	db, err := openStore(c.Root)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var total int
	if err = db.QueryRow(`SELECT COUNT(*) FROM messages WHERE conversation_id='chat'`).Scan(&total); err != nil || total != 2 {
		t.Fatalf("total=%d want=2 err=%v", total, err)
	}
	var reply string
	if err = db.QueryRow(`SELECT reply_to FROM messages WHERE key='chat:2'`).Scan(&reply); err != nil || reply != "chat:1" {
		t.Fatalf("reply_to=%q want=chat:1 err=%v", reply, err)
	}
}

func TestSyncDeduplicatesLegacyRows(t *testing.T) {
	s := fixture(t)
	c := config{Root: t.TempDir(), DataDir: t.TempDir()}
	changeSource(t, s, `DELETE FROM tbmsg_000;
		INSERT INTO tbmsg_000 VALUES (20,101,'chat',7,1,'{"text":"消息一"}','','',1733014800000,0);
		INSERT INTO tbmsg_000 VALUES (21,102,'chat',7,1,'{"text":"回复"}','','{"sourceMessageId":"101"}',1733014801000,0);
		INSERT INTO tbmsg_000 VALUES (30,201,'chat',7,1,'{"text":"同毫秒"}','','',1733014802000,0);
		INSERT INTO tbmsg_000 VALUES (31,202,'chat',7,1,'{"text":"同毫秒"}','','',1733014802000,0)`)

	db, err := openStore(c.Root)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO conversations(id,name,kind,latest) VALUES('chat','项目组','群聊',1733014802000)`,
		`INSERT INTO messages(key,conversation_id,sender,sender_id,timestamp,body,content_type) VALUES('chat:1','chat','张三','7',1733014800000,'消息一',1)`,
		`INSERT INTO messages(key,conversation_id,sender,sender_id,timestamp,body,content_type) VALUES('chat:20','chat','张三','7',1733014800000,'消息一',1)`,
		`INSERT INTO messages(key,conversation_id,sender,sender_id,timestamp,body,content_type,reply_to) VALUES('chat:21','chat','张三','7',1733014801000,'回复',1,'chat:1')`,
		`INSERT INTO message_source(message_key,raw_content,raw_attachments) VALUES('chat:1','{"text":"消息一"}','')`,
		`INSERT INTO assets(id,message_key,name,local_path,kind) VALUES('old-asset','chat:1','a.png','','image')`,
	} {
		if _, err = db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	runSync(t, c, s, 2)
	runSync(t, c, s, 0)

	db, err = openStore(c.Root)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var total, oldExists int
	if err = db.QueryRow(`SELECT COUNT(*) FROM messages WHERE conversation_id='chat'`).Scan(&total); err != nil || total != 4 {
		t.Fatalf("total=%d want=4 err=%v", total, err)
	}
	if err = db.QueryRow(`SELECT COUNT(*) FROM messages WHERE key='chat:1'`).Scan(&oldExists); err != nil || oldExists != 0 {
		t.Fatalf("old duplicate chat:1 still exists: %d err=%v", oldExists, err)
	}
	var reply string
	if err = db.QueryRow(`SELECT reply_to FROM messages WHERE key='chat:21'`).Scan(&reply); err != nil || reply != "chat:20" {
		t.Fatalf("reply_to=%q want=chat:20 err=%v", reply, err)
	}
}
