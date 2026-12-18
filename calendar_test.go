package main

import (
	"crypto/aes"
	"database/sql"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCalendarScheduleText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "calendar.db")
	db, e := sql.Open("sqlite", "file:"+path)
	if e != nil {
		t.Fatal(e)
	}
	for _, q := range []string{
		`CREATE TABLE calendar(calendar_id INTEGER, create_at INTEGER, extension TEXT)`,
		`CREATE TABLE calendar_event(calendar_id INTEGER, subject TEXT, start_time INTEGER, end_time INTEGER, location TEXT, meetingRoom TEXT, meetingRooms TEXT, all_day_event INTEGER)`,
		`INSERT INTO calendar VALUES(42, 1000, '{"interactiveCardId":"card-1"}')`,
		`INSERT INTO calendar VALUES(43, 5000, '{}')`,
		`INSERT INTO calendar_event VALUES(42, '周会', 2000000, 2600000, '', '', '[]', 0)`,
		`INSERT INTO calendar_event VALUES(43, '方案评审', 9000000, 9600000, '', '', '[]', 0)`,
	} {
		if _, e = db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	db.Close()

	lookup, e := loadCalendarFromDB(path)
	if e != nil {
		t.Fatal(e)
	}
	raw := `{"attachments":[{"extension":"{\"widgetName\":\"calendar1024\",\"cardInstanceId\":\"card-1\",\"messageCreateTime\":\"1000\"}"}]}`
	text, ok := lookup.scheduleText(raw)
	if !ok || !strings.Contains(text, "日程：周会") || !strings.Contains(text, "时间：") {
		t.Fatalf("卡片实例匹配失败: %q %v", text, ok)
	}
	fallback := `{"attachments":[{"extension":"{\"widgetName\":\"calendar1024\",\"cardInstanceId\":\"other\",\"messageCreateTime\":\"5200\"}"}]}`
	text, ok = lookup.scheduleText(fallback)
	if !ok || !strings.Contains(text, "日程：方案评审") {
		t.Fatalf("创建时间匹配失败: %q %v", text, ok)
	}
	if _, ok = lookup.scheduleText(`{"attachments":[]}`); ok {
		t.Fatal("非日历卡片不应命中")
	}
}

func TestCalendarRichFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "calendar.db")
	db, e := sql.Open("sqlite", "file:"+path)
	if e != nil {
		t.Fatal(e)
	}
	for _, q := range []string{
		`CREATE TABLE calendar(calendar_id INTEGER, create_at INTEGER, extension TEXT, sender_id INTEGER, owner_uid INTEGER, organizers TEXT)`,
		`CREATE TABLE calendar_event(calendar_id INTEGER, subject TEXT, start_time INTEGER, end_time INTEGER, location TEXT, meetingRoom TEXT, meetingRooms TEXT, all_day_event INTEGER, n_comment TEXT, videoConference TEXT, rrule TEXT, n_alarm_list TEXT)`,
		`INSERT INTO calendar VALUES(101, 1000, '{"interactiveCardId":"card-rich"}', 10001, 10002, '["10001"]')`,
		`INSERT INTO calendar_event VALUES(101, '方案评审', 1733014800000, 1733018400000, '', '三楼会议室', '[]', 0, '讨论第一阶段议程<br>确认排期', '{"roomCode":"123 456 789","url":"https://example.com/meet/demo"}', '{"freq":"WEEKLY","interval":2,"byDayListOfWeek":["WE","FR"]}', '[{"time":15,"type":1}]')`,
	} {
		if _, e = db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	db.Close()

	lookup, e := loadCalendarFromDB(path)
	if e != nil {
		t.Fatal(e)
	}
	raw := `{"attachments":[{"extension":"{\"widgetName\":\"calendar1024\",\"cardInstanceId\":\"card-rich\",\"messageCreateTime\":\"1000\"}"}]}`
	resolve := func(uid string) string {
		if uid == "10001" {
			return "张三"
		}
		return ""
	}
	text, ok := lookup.scheduleText(raw, resolve)
	if !ok {
		t.Fatal("应命中日程卡片")
	}
	for _, want := range []string{
		"日程：方案评审",
		"地点：三楼会议室",
		"组织人：张三",
		"视频会议：123 456 789 [加入会议](https://example.com/meet/demo)",
		"重复：每 2 周（周三、周五）",
		"提醒：提前 15 分钟",
		"备注：讨论第一阶段议程\n确认排期",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("缺少期望字段 %q，实际正文:\n%s", want, text)
		}
	}
	// 无姓名解析器时不输出裸 UID。
	plain, ok := lookup.scheduleText(raw)
	if !ok || strings.Contains(plain, "组织人：") {
		t.Fatalf("未解析出人名时不应输出组织人行: %q", plain)
	}
}

func TestLoadCalendarEventsIncludesWAL(t *testing.T) {
	// 构造一个 WAL 模式的虚拟日历库，使新增日程只存在于 -wal 中。
	work := t.TempDir()
	plainPath := filepath.Join(work, "plain.db")
	db, e := sql.Open("sqlite", "file:"+filepath.ToSlash(plainPath))
	if e != nil {
		t.Fatal(e)
	}
	for _, q := range []string{
		`PRAGMA page_size=4096`,
		`PRAGMA journal_mode=WAL`,
		`PRAGMA wal_autocheckpoint=0`,
		`CREATE TABLE calendar(calendar_id INTEGER, create_at INTEGER, extension TEXT)`,
		`CREATE TABLE calendar_event(calendar_id INTEGER, subject TEXT, start_time INTEGER, end_time INTEGER, location TEXT, meetingRoom TEXT, meetingRooms TEXT, all_day_event INTEGER)`,
		`INSERT INTO calendar VALUES(1, 1000, '{"interactiveCardId":"card-base"}')`,
		`INSERT INTO calendar_event VALUES(1, '基础例会', 2000000, 2600000, '', '', '[]', 0)`,
		`PRAGMA wal_checkpoint(TRUNCATE)`,
		`INSERT INTO calendar VALUES(2, 9000, '{"interactiveCardId":"card-wal"}')`,
		`INSERT INTO calendar_event VALUES(2, 'WAL新增日程', 8000000, 8600000, '', '', '[]', 0)`,
	} {
		if _, e = db.Exec(q); e != nil {
			db.Close()
			t.Fatal(e)
		}
	}
	plainDB, e := os.ReadFile(plainPath)
	if e != nil {
		db.Close()
		t.Fatal(e)
	}
	plainWAL, e := os.ReadFile(plainPath + "-wal")
	if e != nil || len(plainWAL) <= 32 {
		db.Close()
		t.Fatalf("未生成有效 WAL: len=%d err=%v", len(plainWAL), e)
	}
	db.Close()

	// 按版本 2 加密主文件与 WAL 文件（完全使用虚构 UID）。
	dataDir := filepath.Join(work, "account")
	if e = os.MkdirAll(filepath.Join(dataDir, "DBFiles"), 0700); e != nil {
		t.Fatal(e)
	}
	c := config{DataDir: dataDir, UID: "123456789", Version: "2"}
	key, e := snapshotKey(c)
	if e != nil {
		t.Fatal(e)
	}
	block, e := aes.NewCipher(key)
	if e != nil {
		t.Fatal(e)
	}
	encDB := append([]byte(nil), plainDB...)
	for off := 0; off+4096 <= len(encDB); off += 4096 {
		for i := off; i < off+4096; i += 16 {
			block.Encrypt(encDB[i:i+16], encDB[i:i+16])
		}
	}
	encWAL := encryptWALForTest(plainWAL, block)
	if e = os.WriteFile(filepath.Join(dataDir, "DBFiles", "calendar_v2.db"), encDB, 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(dataDir, "DBFiles", "calendar_v2.db-wal"), encWAL, 0600); e != nil {
		t.Fatal(e)
	}

	lookup := loadCalendarEvents(c)
	if lookup == nil {
		t.Fatal("loadCalendarEvents 返回 nil")
	}
	raw := `{"attachments":[{"extension":"{\"widgetName\":\"calendar1024\",\"cardInstanceId\":\"card-wal\",\"messageCreateTime\":\"9000\"}"}]}`
	text, ok := lookup.scheduleText(raw)
	if !ok || !strings.Contains(text, "日程：WAL新增日程") {
		t.Fatalf("未能从 WAL 还原新增日程: %q %v", text, ok)
	}
}

func encryptWALForTest(wal []byte, block interface{ Encrypt(dst, src []byte) }) []byte {
	out := append([]byte(nil), wal...)
	little := binary.BigEndian.Uint32(out) == 0x377f0682
	page := int(binary.BigEndian.Uint32(out[8:]))
	a, b := checksum(out[:24], little, 0, 0)
	binary.BigEndian.PutUint32(out[24:], a)
	binary.BigEndian.PutUint32(out[28:], b)
	for off := 32; off+24+page <= len(out); off += 24 + page {
		frame := out[off : off+24+page]
		if string(frame[8:16]) != string(out[16:24]) {
			break
		}
		for i := 24; i < len(frame); i += 16 {
			block.Encrypt(frame[i:i+16], frame[i:i+16])
		}
		a, b = checksum(frame[:8], little, a, b)
		a, b = checksum(frame[24:], little, a, b)
		binary.BigEndian.PutUint32(frame[16:], a)
		binary.BigEndian.PutUint32(frame[20:], b)
	}
	return out
}
