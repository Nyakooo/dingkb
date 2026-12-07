package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// calendarEvent 是日历库里的一条日程，时间均为毫秒时间戳。
type calendarEvent struct {
	Subject  string
	Start    int64
	End      int64
	Location string
	AllDay   bool
}

// calendarLookup 把钉钉日历记录与日程关联起来，用于还原「日程」卡片消息的正文。
type calendarLookup struct {
	byCard map[string]int64
	byTime []calendarPoint
	events map[int64][]calendarEvent
}

type calendarPoint struct {
	created int64
	calID   int64
}

const calendarMatchWindow = int64(10000)

// loadCalendarEvents 对钉钉日历库及其 WAL 做快照解密并读取；不可用时返回 nil，不影响同步。
func loadCalendarEvents(c config) *calendarLookup {
	if c.DataDir == "" || c.UID == "" {
		return nil
	}
	source := filepath.Join(c.DataDir, "DBFiles", "calendar_v2.db")
	if _, e := os.Stat(source); e != nil {
		return nil
	}
	for attempt := 0; attempt < 2; attempt++ {
		dir, e := os.MkdirTemp("", "dingkb-calendar-*")
		if e != nil {
			return nil
		}
		out, e := snapshotDB(c, "calendar_v2.db", dir)
		if e != nil {
			os.RemoveAll(dir)
			continue
		}
		lookup, e := loadCalendarFromDB(out)
		os.RemoveAll(dir)
		if e == nil {
			return lookup
		}
	}
	// WAL 快照不可用时退回仅解密主文件，避免影响已有日程解析。
	dir, e := os.MkdirTemp("", "dingkb-calendar-*")
	if e != nil {
		return nil
	}
	defer os.RemoveAll(dir)
	out := filepath.Join(dir, "calendar.sqlite")
	if e = decrypt(source, out, c.UID, c.Version, filepath.Join(c.DataDir, "user_config")); e != nil {
		return nil
	}
	lookup, e := loadCalendarFromDB(out)
	if e != nil {
		return nil
	}
	return lookup
}

func loadCalendarFromDB(path string) (*calendarLookup, error) {
	abs, e := filepath.Abs(path)
	if e != nil {
		return nil, e
	}
	u := url.URL{Scheme: "file", Opaque: filepath.ToSlash(abs)}
	// 当临时副本附带解密后的 -wal 文件时，必须以读写模式打开，SQLite 才会完整应用 WAL 帧。
	dsn := u.String()
	if _, err := os.Stat(abs + "-wal"); os.IsNotExist(err) {
		dsn += "?mode=ro"
	}
	db, e := sql.Open("sqlite", dsn)
	if e != nil {
		return nil, e
	}
	defer db.Close()
	out := &calendarLookup{
		byCard: map[string]int64{},
		events: map[int64][]calendarEvent{},
	}
	rows, e := db.Query(`SELECT calendar_id,create_at,coalesce(extension,'') FROM calendar`)
	if e != nil {
		return nil, e
	}
	for rows.Next() {
		var id, created int64
		var extension string
		if e = rows.Scan(&id, &created, &extension); e != nil {
			rows.Close()
			return nil, e
		}
		out.byTime = append(out.byTime, calendarPoint{created: created, calID: id})
		var ext map[string]any
		if json.Unmarshal([]byte(extension), &ext) == nil {
			if card, ok := ext["interactiveCardId"].(string); ok && card != "" {
				out.byCard[card] = id
			}
		}
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return nil, e
	}

	events, e := db.Query(`SELECT calendar_id,subject,start_time,end_time,coalesce(location,''),coalesce(meetingRoom,''),coalesce(meetingRooms,''),coalesce(all_day_event,0) FROM calendar_event`)
	if e != nil {
		return nil, e
	}
	for events.Next() {
		var id int64
		var ev calendarEvent
		var room, rooms string
		var allDay int
		if e = events.Scan(&id, &ev.Subject, &ev.Start, &ev.End, &ev.Location, &room, &rooms, &allDay); e != nil {
			events.Close()
			return nil, e
		}
		ev.AllDay = allDay != 0
		if ev.Location == "" {
			ev.Location = meetingRoomName(room, rooms)
		}
		if strings.TrimSpace(ev.Subject) == "" {
			continue
		}
		out.events[id] = append(out.events[id], ev)
	}
	e = events.Err()
	events.Close()
	if e != nil {
		return nil, e
	}
	return out, nil
}

func meetingRoomName(room, rooms string) string {
	if s := strings.TrimSpace(room); s != "" {
		return s
	}
	var list []map[string]any
	if json.Unmarshal([]byte(rooms), &list) != nil {
		return ""
	}
	for _, m := range list {
		for _, key := range []string{"roomName", "name", "title"} {
			if s, ok := m[key].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

// scheduleText 判断消息是否为日历卡片，并返回带标题与时间的可读正文。
func (l *calendarLookup) scheduleText(raw string) (string, bool) {
	card, created, ok := calendarCardMeta(raw)
	if !ok {
		return "", false
	}
	id, ok := l.byCard[card]
	if !ok {
		id, ok = l.nearestCalendar(created)
	}
	if !ok {
		return "", false
	}
	ev, ok := l.pickEvent(id, created)
	if !ok {
		return "", false
	}
	return ev.text(), true
}

func (l *calendarLookup) nearestCalendar(created int64) (int64, bool) {
	var best int64
	bestDiff := calendarMatchWindow + 1
	for _, p := range l.byTime {
		diff := p.created - created
		if diff < 0 {
			diff = -diff
		}
		if diff <= calendarMatchWindow && diff < bestDiff {
			bestDiff = diff
			best = p.calID
		}
	}
	return best, best != 0
}

func (l *calendarLookup) pickEvent(id, created int64) (calendarEvent, bool) {
	list := l.events[id]
	if len(list) == 0 {
		return calendarEvent{}, false
	}
	chosen := -1
	for i := range list {
		if list[i].Start < created {
			continue
		}
		if chosen < 0 || list[i].Start < list[chosen].Start {
			chosen = i
		}
	}
	if chosen < 0 {
		chosen = 0
		for i := range list {
			if list[i].Start > list[chosen].Start {
				chosen = i
			}
		}
	}
	return list[chosen], true
}

func (ev calendarEvent) text() string {
	start := time.UnixMilli(ev.Start).Local()
	end := time.UnixMilli(ev.End).Local()
	_, offset := start.Zone()
	gmt := fmt.Sprintf("GMT%+d", offset/3600)
	weekdays := []string{"日", "一", "二", "三", "四", "五", "六"}
	day := start.Format("2006-01-02") + " 周" + weekdays[int(start.Weekday())]
	var when string
	switch {
	case ev.AllDay:
		when = day + " 全天"
	case end.After(start) && end.Format("2006-01-02") == start.Format("2006-01-02"):
		when = day + " " + start.Format("15:04") + "-" + end.Format("15:04")
	case end.After(start):
		when = start.Format("2006-01-02 15:04") + " 至 " + end.Format("2006-01-02 15:04")
	default:
		when = day + " " + start.Format("15:04")
	}
	text := "日程：" + ev.Subject + "\n时间：" + when + " (" + gmt + ")"
	if ev.Location != "" {
		text += "\n地点：" + ev.Location
	}
	return text
}

// calendarCardMeta 从卡片消息的原始内容里取出卡片实例 ID 与创建时间。
func calendarCardMeta(raw string) (string, int64, bool) {
	var content struct {
		Attachments []struct {
			Extension json.RawMessage `json:"extension"`
		} `json:"attachments"`
	}
	if json.Unmarshal([]byte(raw), &content) != nil {
		return "", 0, false
	}
	for _, a := range content.Attachments {
		ext := decodeJSONObject(a.Extension)
		if ext == nil {
			continue
		}
		if w, _ := ext["widgetName"].(string); w != "calendar1024" {
			continue
		}
		card, _ := ext["cardInstanceId"].(string)
		created := jsonInt64(ext["messageCreateTime"])
		return card, created, true
	}
	return "", 0, false
}

func decodeJSONObject(raw json.RawMessage) map[string]any {
	var m map[string]any
	if json.Unmarshal(raw, &m) == nil {
		return m
	}
	var s string
	if json.Unmarshal(raw, &s) == nil && json.Unmarshal([]byte(s), &m) == nil {
		return m
	}
	return nil
}

func jsonInt64(v any) int64 {
	switch x := v.(type) {
	case string:
		n, _ := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		return n
	case float64:
		return int64(x)
	case json.Number:
		n, _ := x.Int64()
		return n
	}
	return 0
}
