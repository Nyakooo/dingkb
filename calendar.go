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
	Subject      string
	Start        int64
	End          int64
	Location     string
	AllDay       bool
	OrganizerUID string
	RoomCode     string
	MeetingURL   string
	Comment      string
	Repeat       string
	Alarm        string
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
	senderExpr := "0"
	if tableHasColumn(db, "calendar", "sender_id") {
		senderExpr = "coalesce(sender_id,0)"
	}
	ownerExpr := "0"
	if tableHasColumn(db, "calendar", "owner_uid") {
		ownerExpr = "coalesce(owner_uid,0)"
	}
	orgExpr := "''"
	if tableHasColumn(db, "calendar", "organizers") {
		orgExpr = "coalesce(organizers,'')"
	}
	organizerByCal := map[int64]string{}
	rows, e := db.Query(fmt.Sprintf(`SELECT calendar_id,create_at,coalesce(extension,''),%s,%s,%s FROM calendar`, senderExpr, ownerExpr, orgExpr))
	if e != nil {
		return nil, e
	}
	for rows.Next() {
		var id, created, senderID, ownerUID int64
		var extension, organizers string
		if e = rows.Scan(&id, &created, &extension, &senderID, &ownerUID, &organizers); e != nil {
			rows.Close()
			return nil, e
		}
		out.byTime = append(out.byTime, calendarPoint{created: created, calID: id})
		if uid := calendarOrganizerUID(senderID, ownerUID, organizers); uid != "" {
			organizerByCal[id] = uid
		}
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

	commentExpr := "''"
	if tableHasColumn(db, "calendar_event", "n_comment") {
		commentExpr = "coalesce(n_comment,'')"
	}
	videoExpr := "''"
	if tableHasColumn(db, "calendar_event", "videoConference") {
		videoExpr = "coalesce(videoConference,'')"
	}
	rruleExpr := "''"
	if tableHasColumn(db, "calendar_event", "rrule") {
		rruleExpr = "coalesce(rrule,'')"
	}
	alarmExpr := "''"
	if tableHasColumn(db, "calendar_event", "n_alarm_list") {
		alarmExpr = "coalesce(n_alarm_list,'')"
	}
	events, e := db.Query(fmt.Sprintf(`SELECT calendar_id,subject,start_time,end_time,coalesce(location,''),coalesce(meetingRoom,''),coalesce(meetingRooms,''),coalesce(all_day_event,0),%s,%s,%s,%s FROM calendar_event`, commentExpr, videoExpr, rruleExpr, alarmExpr))
	if e != nil {
		return nil, e
	}
	for events.Next() {
		var id int64
		var ev calendarEvent
		var room, rooms, comment, video, rrule, alarm string
		var allDay int
		if e = events.Scan(&id, &ev.Subject, &ev.Start, &ev.End, &ev.Location, &room, &rooms, &allDay, &comment, &video, &rrule, &alarm); e != nil {
			events.Close()
			return nil, e
		}
		ev.AllDay = allDay != 0
		if ev.Location == "" {
			ev.Location = meetingRoomName(room, rooms)
		}
		ev.OrganizerUID = organizerByCal[id]
		ev.RoomCode, ev.MeetingURL = parseVideoConference(video)
		ev.Comment = plainTemplateText(comment)
		ev.Repeat = formatCalendarRepeat(rrule)
		ev.Alarm = formatCalendarAlarm(alarm)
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

func calendarOrganizerUID(senderID, ownerUID int64, organizers string) string {
	var list []string
	if json.Unmarshal([]byte(organizers), &list) == nil {
		for _, v := range list {
			v = strings.TrimSpace(v)
			if v != "" && v != "0" {
				return v
			}
		}
	}
	if senderID > 0 {
		return strconv.FormatInt(senderID, 10)
	}
	if ownerUID > 0 {
		return strconv.FormatInt(ownerUID, 10)
	}
	return ""
}

func parseVideoConference(raw string) (string, string) {
	if strings.TrimSpace(raw) == "" {
		return "", ""
	}
	var v struct {
		RoomCode string `json:"roomCode"`
		URL      string `json:"url"`
	}
	if json.Unmarshal([]byte(raw), &v) != nil {
		return "", ""
	}
	code := strings.TrimSpace(v.RoomCode)
	link := strings.TrimSpace(v.URL)
	if link != "" {
		parsed, err := url.Parse(link)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" {
			link = ""
		}
	}
	return code, link
}

func formatCalendarRepeat(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	var r struct {
		Freq     string   `json:"freq"`
		Interval int      `json:"interval"`
		Until    int64    `json:"until"`
		ByDay    []string `json:"byDayListOfWeek"`
	}
	if json.Unmarshal([]byte(raw), &r) != nil {
		return ""
	}
	units := map[string]string{"DAILY": "天", "WEEKLY": "周", "MONTHLY": "月", "YEARLY": "年"}
	unit := units[strings.ToUpper(strings.TrimSpace(r.Freq))]
	if unit == "" {
		return ""
	}
	out := "每" + unit
	if r.Interval > 1 {
		out = fmt.Sprintf("每 %d %s", r.Interval, unit)
	}
	dayNames := map[string]string{"MO": "周一", "TU": "周二", "WE": "周三", "TH": "周四", "FR": "周五", "SA": "周六", "SU": "周日"}
	var days []string
	for _, d := range r.ByDay {
		if label := dayNames[strings.ToUpper(strings.TrimSpace(d))]; label != "" {
			days = append(days, label)
		}
	}
	if len(days) > 0 {
		out += "（" + strings.Join(days, "、") + "）"
	}
	if r.Until > 0 {
		out += "，至 " + time.UnixMilli(r.Until).Local().Format("2006-01-02")
	}
	return out
}

func formatCalendarAlarm(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	var list []struct {
		Time int `json:"time"`
	}
	if json.Unmarshal([]byte(raw), &list) != nil || len(list) == 0 {
		return ""
	}
	m := list[0].Time
	if m < 0 {
		return ""
	}
	if m == 0 {
		return "日程开始时"
	}
	if m%1440 == 0 {
		return fmt.Sprintf("提前 %d 天", m/1440)
	}
	if m%60 == 0 {
		return fmt.Sprintf("提前 %d 小时", m/60)
	}
	return fmt.Sprintf("提前 %d 分钟", m)
}

// scheduleText 判断消息是否为日历卡片，并返回带关键信息的可读正文。
func (l *calendarLookup) scheduleText(raw string, resolveName ...func(string) string) (string, bool) {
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
	organizer := ""
	if ev.OrganizerUID != "" && len(resolveName) > 0 && resolveName[0] != nil {
		if name := strings.TrimSpace(resolveName[0](ev.OrganizerUID)); name != "" && name != ev.OrganizerUID {
			organizer = name
		}
	}
	return ev.text(organizer), true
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

func (ev calendarEvent) text(organizer string) string {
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
	if organizer != "" {
		text += "\n组织人：" + organizer
	}
	if ev.RoomCode != "" && ev.MeetingURL != "" {
		text += "\n视频会议：" + ev.RoomCode + " [加入会议](" + strings.ReplaceAll(ev.MeetingURL, ")", "%29") + ")"
	} else if ev.RoomCode != "" {
		text += "\n视频会议：" + ev.RoomCode
	} else if ev.MeetingURL != "" {
		text += "\n视频会议：[加入会议](" + strings.ReplaceAll(ev.MeetingURL, ")", "%29") + ")"
	}
	if ev.Repeat != "" {
		text += "\n重复：" + ev.Repeat
	}
	if ev.Alarm != "" {
		text += "\n提醒：" + ev.Alarm
	}
	if ev.Comment != "" {
		text += "\n备注：" + ev.Comment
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
