package main

import (
	"database/sql"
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
