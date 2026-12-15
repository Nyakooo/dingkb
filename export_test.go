package main

import (
	"crypto/aes"
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func fixture(t testing.TB) *chatStore {
	t.Helper()
	p := filepath.Join(t.TempDir(), "db")
	db, e := sql.Open("sqlite", p)
	if e != nil {
		t.Fatal(e)
	}
	queries := []string{`CREATE TABLE tbconversation (cid TEXT,title TEXT,type INTEGER,memberCount INTEGER,lastModify INTEGER,top INTEGER,status INTEGER)`, `CREATE TABLE tbuser_profile_v2(uid INTEGER,realName TEXT,nick TEXT)`, `CREATE TABLE im_image_info(cid TEXT,mid INTEGER,local_path TEXT,url TEXT)`, `CREATE TABLE tbmsg_000 (primaryKey INTEGER,mid INTEGER,cid TEXT,senderId INTEGER,contentType INTEGER,content TEXT,attachments TEXT,extension TEXT,createdAt INTEGER,recallStatus INTEGER)`, `INSERT INTO tbconversation VALUES ('chat','项目组',2,3,100,0,1)`, `INSERT INTO tbuser_profile_v2 VALUES (7,'张三','')`, `INSERT INTO tbmsg_000 VALUES (1,101,'chat',7,1,'{"text":"消息一"}','','{"interaction":"{\"sampleEmotions\":[{\"count\":1,\"emotionTypeV2\":1,\"name\":\"OK\",\"uids\":[7]}]}"}',1733014800000,0)`}
	for _, q := range queries {
		if _, e = db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	db.Close()
	s, e := openChatDB(p)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.db.Close() })
	return s
}
func TestDisplayNameFromQuote(t *testing.T) {
	// 真实姓名只出现在被引用消息的 atOpenIds 里，且外层是转义后的 JSON 字符串。
	raw := `{"attachments":[{"extension":"{\"sourceMessageModel\":\"{\\\"content\\\":{\\\"atOpenIds\\\":{\\\"100000003\\\":\\\"王五(小五)\\\"}}}\"}"}]}`
	names := displayNameMap([]item{{cid: "c", senderID: "100000003", raw: raw}})
	if got := cleanDisplayName(names["100000003"]); got != "王五(小五)" {
		t.Fatalf("atOpenIds 姓名映射错误: %q", got)
	}
	if got := cleanDisplayName("李四(李四)"); got != "李四" {
		t.Fatalf("重复姓名未收拢: %q", got)
	}
}

func TestDisplayNameFromSourceNick(t *testing.T) {
	x := item{
		cid:         "c",
		senderID:    "1",
		extension:   `{"sourceSenderId":"100000003"}`,
		attachments: `["{\"type\":1200,\"extension\":{\"sourceNick\":\"王五(小五)\"}}"]`,
	}
	if got := displayNameMap([]item{x})["100000003"]; got != "王五(小五)" {
		t.Fatalf("sourceNick 姓名映射错误: %q", got)
	}
}

func TestReadItemsReactions(t *testing.T) {
	s := fixture(t)
	items, e := readItemsForUser(s, "", nil)
	if e != nil {
		t.Fatal(e)
	}
	if len(items) != 1 || items[0].reactions == "" {
		t.Fatalf("未读取表情回应: %+v", items)
	}
	var rs []storedReaction
	if e = json.Unmarshal([]byte(items[0].reactions), &rs); e != nil {
		t.Fatal(e)
	}
	if len(rs) != 1 || rs[0].Name != "OK" || rs[0].Count != 1 || len(rs[0].Users) != 1 || rs[0].Users[0] != "张三" {
		t.Fatalf("表情回应不符: %s", items[0].reactions)
	}
}

func TestReadItemsCreatorTypeNotice(t *testing.T) {
	p := filepath.Join(t.TempDir(), "db")
	db, e := sql.Open("sqlite", p)
	if e != nil {
		t.Fatal(e)
	}
	queries := []string{
		`CREATE TABLE tbconversation (cid TEXT,title TEXT,type INTEGER,memberCount INTEGER,lastModify INTEGER,top INTEGER,status INTEGER)`,
		`CREATE TABLE tbuser_profile_v2(uid INTEGER,realName TEXT,nick TEXT)`,
		`CREATE TABLE tbmsg_000 (primaryKey INTEGER,mid INTEGER,cid TEXT,senderId INTEGER,contentType INTEGER,creatorType INTEGER,content TEXT,attachments TEXT,extension TEXT,createdAt INTEGER,recallStatus INTEGER)`,
		`INSERT INTO tbconversation VALUES ('g1','示例群',2,3,200,0,1)`,
		`INSERT INTO tbuser_profile_v2 VALUES (7,'张三','')`,
		`INSERT INTO tbmsg_000 VALUES (1,101,'g1',7,1,1,'{"text":"普通消息"}','','{}',1733014800000,0)`,
		`INSERT INTO tbmsg_000 VALUES (2,102,'g1',7,1,2,'{"text":"群动态推送由管理员开启"}','','{}',1733014860000,0)`,
	}
	for _, q := range queries {
		if _, e = db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	db.Close()
	s, e := openChatDB(p)
	if e != nil {
		t.Fatal(e)
	}
	defer s.db.Close()
	items, e := readItemsForUser(s, "", nil)
	if e != nil {
		t.Fatal(e)
	}
	if len(items) != 2 {
		t.Fatalf("期望 2 条消息，实际 %d", len(items))
	}
	if items[0].notice {
		t.Fatalf("creatorType=1 普通消息不应判定为系统通知")
	}
	if !items[1].notice {
		t.Fatalf("creatorType=2 系统消息应判定为系统通知")
	}
}

func TestResolveAtMentions(t *testing.T) {
	got := resolveAtMentions(
		"@10000001 @10000002 @10 请看下，邮箱 user@163.com 勿改",
		`{"10000001":"张三(张三)","10":"所有人"}`,
		map[string]string{"10000002": "李四"},
	)
	want := "@张三 @李四 @所有人 请看下，邮箱 user@163.com 勿改"
	if got != want {
		t.Fatalf("期望 %q，实际 %q", want, got)
	}
}

func TestReadItemsAtIdsColumn(t *testing.T) {
	p := filepath.Join(t.TempDir(), "db")
	db, e := sql.Open("sqlite", p)
	if e != nil {
		t.Fatal(e)
	}
	queries := []string{
		`CREATE TABLE tbconversation (cid TEXT,title TEXT,type INTEGER,memberCount INTEGER,lastModify INTEGER,top INTEGER,status INTEGER)`,
		`CREATE TABLE tbuser_profile_v2(uid INTEGER,realName TEXT,nick TEXT)`,
		`CREATE TABLE tbmsg_000 (primaryKey INTEGER,mid INTEGER,cid TEXT,senderId INTEGER,contentType INTEGER,creatorType INTEGER,content TEXT,attachments TEXT,extension TEXT,atIds TEXT,createdAt INTEGER,recallStatus INTEGER)`,
		`INSERT INTO tbconversation VALUES ('g1','示例群',2,3,200,0,1)`,
		`INSERT INTO tbuser_profile_v2 VALUES (7,'王五','')`,
		`INSERT INTO tbmsg_000 VALUES (1,101,'g1',7,1,1,'{"text":"@10000001 @10000002"}','','{}','{"10000001":"张三","10000002":"李四"}',1733014800000,0)`,
	}
	for _, q := range queries {
		if _, e = db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	db.Close()
	s, e := openChatDB(p)
	if e != nil {
		t.Fatal(e)
	}
	defer s.db.Close()
	items, e := readItemsForUser(s, "", nil)
	if e != nil {
		t.Fatal(e)
	}
	if len(items) != 1 || items[0].text != "@张三 @李四" {
		t.Fatalf("@UID 未还原为人名: %+v", items)
	}
}

func TestSingleImageDeduplication(t *testing.T) {
	dir := t.TempDir()
	thumb := filepath.Join(dir, "thumb.jpg")
	hd := filepath.Join(dir, "hd.jpg")
	blur := filepath.Join(dir, "blur.jpg")
	if err := os.WriteFile(thumb, make([]byte, 16), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hd, make([]byte, 256), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(blur, make([]byte, 8), 0o600); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"blurredPath": blur})
	x := item{
		kind: 2,
		raw:  string(raw),
		images: []attachment{
			{name: "thumb.jpg", path: thumb},
			{name: "hd.jpg", path: hd},
			{name: "missing.jpg", path: filepath.Join(dir, "missing.jpg")},
		},
	}
	got := attachments(x)
	if len(got) != 1 || got[0].path != hd {
		t.Fatalf("单图消息应只保留最清晰的一张，实际 %+v", got)
	}
	fallback := attachments(item{kind: 2, raw: string(raw)})
	if len(fallback) != 1 || fallback[0].path != blur {
		t.Fatalf("无原图时应回退到 blurredPath，实际 %+v", fallback)
	}
}

func TestMixedMessageImageDeduplication(t *testing.T) {
	dir := t.TempDir()
	img1Thumb := filepath.Join(dir, "1_thumb.webp")
	img1HD := filepath.Join(dir, "1_hd.png")
	img2Thumb := filepath.Join(dir, "2_thumb.webp")
	img2HD := filepath.Join(dir, "2_hd.png")
	for p, sz := range map[string]int{img1Thumb: 16, img1HD: 256, img2Thumb: 20, img2HD: 512} {
		if err := os.WriteFile(p, make([]byte, sz), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	x := item{
		kind: 3100,
		images: []attachment{
			{name: "1_thumb.webp", path: img1Thumb, remote: "https://example.com/media/img1.png_620x10000q90.webp?x=1"},
			{name: "1_hd.png", path: img1HD, remote: "https://example.com/media/img1.png?x=2"},
			{name: "2_thumb.webp", path: img2Thumb, remote: "https://example.com/media/img2.png_620x10000q90.webp"},
			{name: "2_hd.png", path: img2HD, remote: "https://example.com/media/img2.png"},
		},
	}
	got := attachments(x)
	if len(got) != 2 || got[0].path != img1HD || got[1].path != img2HD {
		t.Fatalf("图文混排应按图片去重并各保留高清图，实际 %+v", got)
	}
	linkRaw, _ := json.Marshal(map[string]any{"attachments": []any{map[string]any{"url": "https://example.com/app"}}})
	if linkAtts := attachments(item{kind: 102, raw: string(linkRaw)}); len(linkAtts) != 0 {
		t.Fatalf("分享链接卡片不应生成附件记录，实际 %+v", linkAtts)
	}
}

func TestSyncSQLiteCleansDuplicateAssetsWithForeignKeys(t *testing.T) {
	root := t.TempDir()
	db, err := openStore(root)
	if err != nil {
		t.Fatal(err)
	}
	// 预先写入带有 thumbnails 和 asset_remote 外键引用的重复图片资产。
	msgKey := "chat:1"
	id0 := idHash(msgKey + "\x000")
	id1 := idHash(msgKey + "\x001")
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO conversations(id,name,kind,latest) VALUES('chat','示例群','群聊',1733014800000)`, nil},
		{`INSERT INTO messages(key,conversation_id,sender,sender_id,timestamp,body,content_type,reactions,notice) VALUES(?,'chat','张三','7',1733014800000,'[图片]',2,'',0)`, []any{msgKey}},
		{`INSERT INTO assets(id,message_key,name,source,local_path,kind) VALUES(?,?, 'thumb.jpg','','','image')`, []any{id0, msgKey}},
		{`INSERT INTO assets(id,message_key,name,source,local_path,kind) VALUES(?,?, 'hd.jpg','','','image')`, []any{id1, msgKey}},
		{`INSERT INTO thumbnails(asset_id,local_path) VALUES(?,'thumbs/1.webp')`, []any{id1}},
		{`INSERT INTO asset_remote(asset_id,url) VALUES(?,'https://example.com/media/a.jpg')`, []any{id1}},
	} {
		if _, err := db.Exec(q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	// 构造源库：同一条图片消息在 im_image_info 里有两行，syncSQLite 应合并为 1 条并无外键冲突。
	srcDir := t.TempDir()
	hd := filepath.Join(srcDir, "hd.jpg")
	thumb := filepath.Join(srcDir, "thumb.jpg")
	_ = os.WriteFile(thumb, make([]byte, 16), 0o600)
	_ = os.WriteFile(hd, make([]byte, 256), 0o600)
	srcPath := filepath.Join(srcDir, "chat.db")
	sdb, err := sql.Open("sqlite", srcPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE tbconversation (cid TEXT,title TEXT,type INTEGER,memberCount INTEGER,lastModify INTEGER,top INTEGER,status INTEGER)`,
		`CREATE TABLE tbuser_profile_v2(uid INTEGER,realName TEXT,nick TEXT)`,
		`CREATE TABLE im_image_info(cid TEXT,mid INTEGER,local_path TEXT,url TEXT)`,
		`CREATE TABLE tbmsg_000 (primaryKey INTEGER,mid INTEGER,cid TEXT,senderId INTEGER,contentType INTEGER,content TEXT,attachments TEXT,extension TEXT,createdAt INTEGER,recallStatus INTEGER)`,
		`INSERT INTO tbconversation VALUES ('chat','示例群',2,3,100,0,1)`,
		`INSERT INTO tbuser_profile_v2 VALUES (7,'张三','')`,
		`INSERT INTO tbmsg_000 VALUES (1,101,'chat',7,2,'{"text":"[图片]"}','','{}',1733014800000,0)`,
	} {
		if _, err := sdb.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := sdb.Exec(`INSERT INTO im_image_info VALUES ('chat',101,?,'https://example.com/media/a.jpg_200x200.webp'),('chat',101,?,'https://example.com/media/a.jpg')`, thumb, hd); err != nil {
		t.Fatal(err)
	}
	sdb.Close()

	store, err := openChatDB(srcPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	if _, err := syncSQLite(t.Context(), config{Root: root}, store, nil); err != nil {
		t.Fatalf("syncSQLite 清理重复资产不应触发外键错误: %v", err)
	}
	db, err = openStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var cnt int
	if err := db.QueryRow(`SELECT COUNT(*) FROM assets WHERE message_key=?`, msgKey).Scan(&cnt); err != nil || cnt != 1 {
		t.Fatalf("期望去重后剩余 1 条资产，实际 cnt=%d err=%v", cnt, err)
	}
}

func TestReadItemsReplyToTarget(t *testing.T) {
	p := filepath.Join(t.TempDir(), "db")
	db, e := sql.Open("sqlite", p)
	if e != nil {
		t.Fatal(e)
	}
	queries := []string{
		`CREATE TABLE tbconversation (cid TEXT,title TEXT,type INTEGER,memberCount INTEGER,lastModify INTEGER,top INTEGER,status INTEGER)`,
		`CREATE TABLE tbuser_profile_v2(uid INTEGER,realName TEXT,nick TEXT)`,
		`CREATE TABLE tbmsg_000 (primaryKey INTEGER,mid INTEGER,cid TEXT,senderId INTEGER,contentType INTEGER,content TEXT,attachments TEXT,extension TEXT,createdAt INTEGER,recallStatus INTEGER)`,
		`INSERT INTO tbconversation VALUES ('g1','示例群',2,3,200,0,1)`,
		`INSERT INTO tbuser_profile_v2 VALUES (7,'张三',''),(8,'李四','')`,
		`INSERT INTO tbmsg_000 VALUES (10,9001,'g1',7,1,'{"text":"原消息"}','','{}',1733014800000,0)`,
		`INSERT INTO tbmsg_000 VALUES (11,9002,'g1',8,1200,'{"attachments":[{"extension":{"markdown":"> ###### 张三\\n> 原消息\\n\\n---\\n#### 收到"}}]}','','{"sourceMessageId":"9001"}',1733014860000,0)`,
	}
	for _, q := range queries {
		if _, e = db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	db.Close()
	s, e := openChatDB(p)
	if e != nil {
		t.Fatal(e)
	}
	defer s.db.Close()
	items, e := readItemsForUser(s, "", nil)
	if e != nil {
		t.Fatal(e)
	}
	if len(items) != 2 || items[1].replyTo != "g1:10" {
		t.Fatalf("引用消息未正确关联原消息 key，实际 %+v", items)
	}
}

func TestSyncEncryptedSnapshot(t *testing.T) {
	s := fixture(t)
	var seq int
	var name, src string
	if e := s.db.QueryRow(`PRAGMA database_list`).Scan(&seq, &name, &src); e != nil {
		t.Fatal(e)
	}
	plain, e := os.ReadFile(src)
	if e != nil {
		t.Fatal(e)
	}
	sum := md5.Sum([]byte("123"))
	key := []byte(hex.EncodeToString(sum[:])[:16])
	cipher, e := aes.NewCipher(key)
	if e != nil {
		t.Fatal(e)
	}
	encrypted := append([]byte(nil), plain...)
	for off := 0; off+4096 <= len(encrypted); off += 4096 {
		for i := off; i < off+4096; i += 16 {
			cipher.Encrypt(encrypted[i:i+16], encrypted[i:i+16])
		}
	}
	base := t.TempDir()
	dir := filepath.Join(base, "account_v2")
	if e = os.MkdirAll(filepath.Join(dir, "DBFiles"), 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(dir, "DBFiles", "dingtalk.db"), encrypted, 0600); e != nil {
		t.Fatal(e)
	}
	c := config{DataDir: dir, UID: "123", Version: "2", Root: filepath.Join(base, "output")}
	for i := 0; i < 2; i++ {
		n, e := syncOnce(c)
		if e != nil || n != 1-i {
			t.Fatalf("cycle %d: count=%d err=%v", i, n, e)
		}
	}
}
func TestSingleConversationUsesContactName(t *testing.T) {
	s := fixture(t)
	var seq int
	var schema, dbPath string
	if e := s.db.QueryRow(`PRAGMA database_list`).Scan(&seq, &schema, &dbPath); e != nil {
		t.Fatal(e)
	}
	writable, e := sql.Open("sqlite", dbPath)
	if e != nil {
		t.Fatal(e)
	}
	defer writable.Close()
	if _, e := writable.Exec(`INSERT INTO tbuser_profile_v2 VALUES (8,'李四','')`); e != nil {
		t.Fatal(e)
	}
	if _, e := writable.Exec(`INSERT INTO tbconversation VALUES ('7:8','',1,2,100,0,1)`); e != nil {
		t.Fatal(e)
	}
	if _, e := writable.Exec(`INSERT INTO tbmsg_000 VALUES (2,102,'7:8',8,1,'{"text":"你好"}','','',1733014800000,0)`); e != nil {
		t.Fatal(e)
	}
	items, e := readItemsForUser(s, "7", nil)
	if e != nil {
		t.Fatal(e)
	}
	for _, v := range items {
		if v.cid == "7:8" {
			if v.title != "李四" {
				t.Fatalf("单聊未解析联系人名称：%q", v.title)
			}
			return
		}
	}
	t.Fatal("未找到单聊")
}

func TestReadItemsWithoutImageTable(t *testing.T) {
	s := fixture(t)
	var seq int
	var name, path string
	if err := s.db.QueryRow(`PRAGMA database_list`).Scan(&seq, &name, &path); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`DROP TABLE im_image_info`); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO tbmsg_000 VALUES (2,102,'chat',7,2,'{"filepath":"/tmp/photo.png","filename":"photo.png"}','','',1733014800001,0)`); err != nil {
		t.Fatal(err)
	}
	items, err := readItems(s)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || len(items[1].images) != 1 || items[1].images[0].name != "photo.png" {
		t.Fatalf("image fallback failed: %+v", items)
	}
}

func TestResolveCaretUIDs(t *testing.T) {
	names := map[string]string{"100001": "张三(张三)"}
	profiles := map[string]string{"100002": "李四"}
	got := resolveCaretUIDs("^100001 已将^100002 添加为群管理员", "", names, profiles)
	want := "张三 已将李四 添加为群管理员"
	if got != want {
		t.Fatalf("系统通知 ^UID 解析异常: got=%q want=%q", got, want)
	}
	// 避免误伤幂运算或未知 UID
	if unchanged := resolveCaretUIDs("2^100001 与 ^999999", "", names, profiles); unchanged != "2^100001 与 ^999999" {
		t.Fatalf("不应误替换: got=%q", unchanged)
	}
}
