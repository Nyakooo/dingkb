package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// cardInstanceID only identifies the card carried by a message, never guesses from text.
func cardInstanceID(raw string) string {
	var m struct {
		Attachments []struct {
			Extension json.RawMessage `json:"extension"`
		} `json:"attachments"`
	}
	if json.Unmarshal([]byte(raw), &m) != nil {
		return ""
	}
	for _, a := range m.Attachments {
		ext := a.Extension
		var encoded string
		if json.Unmarshal(ext, &encoded) == nil {
			ext = []byte(encoded)
		}
		var v struct {
			ID json.RawMessage `json:"cardInstanceId"`
		}
		if json.Unmarshal(ext, &v) != nil {
			continue
		}
		var id string
		if json.Unmarshal(v.ID, &id) != nil {
			id = string(v.ID)
		}
		if _, err := strconv.ParseUint(id, 10, 64); err == nil && id != "0" {
			return id
		}
	}
	return ""
}

type loadedCard struct {
	ID       json.Number `json:"CARD_INSTANCE_ID"`
	Modified int64       `json:"CARD_MODIFIED_AT"`
	Data     struct {
		Items []cardNode `json:"items"`
	} `json:"dataContent"`
}

type loadedCalendarCard struct {
	ID       json.Number `json:"CARD_INSTANCE_ID"`
	Modified int64       `json:"CARD_MODIFIED_AT"`
	Calendar json.Number `json:"calendarId"`
	Title    string      `json:"title"`
	Desc     string      `json:"desc"`
}

type loadedAttendanceReminder struct {
	ID       json.Number `json:"CARD_INSTANCE_ID"`
	Modified int64       `json:"CARD_MODIFIED_AT"`
	Title    string      `json:"title"`
	Subtitle string      `json:"subTitle"`
	Text     string      `json:"text"`
	SendTime string      `json:"sendTime"`
}

type loadedAttendanceResult struct {
	ID        json.Number `json:"CARD_INSTANCE_ID"`
	Modified  int64       `json:"CARD_MODIFIED_AT"`
	CardTitle string      `json:"cardTitle"`
	Title     string      `json:"title"`
	Today     string      `json:"today"`
	Items     []struct {
		Title string `json:"title"`
		Text  string `json:"text"`
	} `json:"contentList"`
}

type loadedContentCard struct {
	ID       json.Number `json:"CARD_INSTANCE_ID"`
	Modified int64       `json:"CARD_MODIFIED_AT"`
	Config   struct {
		Title            string `json:"title"`
		TitleDescription string `json:"titleDescription"`
	} `json:"config"`
	Content  string `json:"content"`
	Markdown struct {
		Items []cardNode `json:"items"`
	} `json:"markdown"`
}

type loadedLoginCard struct {
	ID          json.Number `json:"CARD_INSTANCE_ID"`
	Modified    int64       `json:"CARD_MODIFIED_AT"`
	LoginTime   string      `json:"loginTime"`
	LoginDevice string      `json:"loginDevice"`
	LoginMethod string      `json:"loginMethod"`
}

type loadedGenericCard struct {
	ID          json.Number `json:"CARD_INSTANCE_ID"`
	Modified    int64       `json:"CARD_MODIFIED_AT"`
	Title       string      `json:"title"`
	CardTitle   string      `json:"cardTitle"`
	HeaderTitle string      `json:"headerTitle"`
	Summary     string      `json:"summary"`
	Desc        string      `json:"desc"`
	Content     string      `json:"content"`
	Text        string      `json:"text"`
	ContentList []struct {
		Title string `json:"title"`
		Text  string `json:"text"`
	} `json:"contentList"`
}

type loadedMeetingCard struct {
	ID           json.Number `json:"CARD_INSTANCE_ID"`
	Modified     int64       `json:"CARD_MODIFIED_AT"`
	Title        string      `json:"title"`
	Start        int64       `json:"startTime"`
	Duration     string      `json:"durationMicros"`
	Creator      string      `json:"creatorNick"`
	Owner        string      `json:"nonOperatorNick"`
	SmartSummary string      `json:"smartSummaryContent"`
}
type cardResult struct {
	Raw              string
	Modified         int64
	Text             string
	Complete         bool
	PreviousComplete string
}
type cardNode struct {
	Type string `json:"type"`
	Data struct {
		Text  string            `json:"text"`
		URL   string            `json:"url"`
		Head  []cardRow         `json:"head"`
		Body  []cardRow         `json:"body"`
		Items []json.RawMessage `json:"items"`
	} `json:"data"`
	Style struct {
		Bold int `json:"bold"`
		Size int `json:"size"`
	} `json:"style"`
}
type cardRow struct {
	Content []struct {
		Content []cardNode `json:"content"`
	} `json:"content"`
}

func cardText(nodes []cardNode) string {
	var out strings.Builder
	for _, n := range nodes {
		switch n.Type {
		case "text":
			text := n.Data.Text
			if text != "" && n.Style.Bold != 0 {
				text = "**" + text + "**"
			}
			out.WriteString(text)
		case "link":
			if strings.HasPrefix(n.Data.URL, "https://") || strings.HasPrefix(n.Data.URL, "http://") {
				out.WriteString("[" + n.Data.Text + "](" + strings.ReplaceAll(n.Data.URL, ")", "%29") + ")")
			} else {
				out.WriteString(n.Data.Text)
			}
		case "paragraphSpace":
			out.WriteString("\n\n")
		case "table":
			rows := append(append([]cardRow{}, n.Data.Head...), n.Data.Body...)
			if len(rows) == 0 {
				continue
			}
			out.WriteString("\n\n")
			for i, row := range rows {
				out.WriteString("| ")
				for _, cell := range row.Content {
					out.WriteString(strings.ReplaceAll(strings.ReplaceAll(cardText(cell.Content), "|", "\\|"), "\n", " "))
					out.WriteString(" | ")
				}
				out.WriteString("\n")
				if i == 0 {
					out.WriteString("| ")
					for range row.Content {
						out.WriteString("--- | ")
					}
					out.WriteString("\n")
				}
			}
			out.WriteString("\n")
		case "unorderedList", "orderedList":
			for index, raw := range n.Data.Items {
				var item struct {
					Content []cardNode `json:"content"`
					Data    struct {
						Text string `json:"text"`
					} `json:"data"`
				}
				if json.Unmarshal(raw, &item) == nil {
					text := cardText(item.Content)
					if text == "" {
						text = item.Data.Text
					}
					if text != "" {
						if n.Type == "orderedList" {
							fmt.Fprintf(&out, "\n%d. ", index+1)
						} else {
							out.WriteString("\n- ")
						}
						out.WriteString(text)
					}
				}
			}
			out.WriteString("\n")
		}
	}
	return strings.TrimSpace(out.String())
}

// Parse only complete JSON objects with both a known instance ID and card content.
func findLoadedCards(data []byte, wanted map[string]bool, out map[string]string) {
	found := map[string]cardResult{}
	findCardObjects(data, wanted, found)
	for id, c := range found {
		out[id] = c.Text
	}
}

func cardNodesComplete(nodes []cardNode) bool {
	for _, n := range nodes {
		switch n.Type {
		case "text", "paragraphSpace":
		case "link":
			if n.Data.URL != "" && !strings.HasPrefix(n.Data.URL, "https://") && !strings.HasPrefix(n.Data.URL, "http://") {
				return false
			}
		case "table":
			if len(n.Data.Head) == 0 {
				return false
			}
			for _, row := range append(append([]cardRow{}, n.Data.Head...), n.Data.Body...) {
				for _, cell := range row.Content {
					if !cardNodesComplete(cell.Content) {
						return false
					}
				}
			}
		case "unorderedList", "orderedList":
			for _, raw := range n.Data.Items {
				var item struct {
					Content []cardNode `json:"content"`
					Data    struct {
						Text string `json:"text"`
					} `json:"data"`
				}
				if json.Unmarshal(raw, &item) != nil || !cardNodesComplete(item.Content) || (len(item.Content) == 0 && item.Data.Text == "") {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}

func findCardObjects(data []byte, wanted map[string]bool, out map[string]cardResult) {
	for off := 0; off < len(data); {
		at := -1
		for _, key := range [][]byte{[]byte(`"sourceUrl"`), []byte(`"dataContent"`), []byte(`"CARD_INSTANCE_ID"`), []byte(`"smartSummaryContent"`)} {
			if i := bytes.Index(data[off:], key); i >= 0 && (at < 0 || i < at) {
				at = i
			}
		}
		if at < 0 {
			return
		}
		keyPos := off + at
		i := keyPos - 1
		for i >= 0 && (data[i] == ' ' || data[i] == '\t' || data[i] == '\r' || data[i] == '\n') {
			i--
		}
		if i >= 0 && data[i] == '{' {
			acceptCardObject(data[i:], wanted, out)
		} else if bytes.HasPrefix(data[keyPos:], []byte(`"dataContent"`)) ||
			bytes.HasPrefix(data[keyPos:], []byte(`"CARD_INSTANCE_ID"`)) ||
			bytes.HasPrefix(data[keyPos:], []byte(`"smartSummaryContent"`)) {
			// The first property may vary; try nearby enclosing objects, bounded
			// so unrelated client data cannot trigger an unbounded search.
			start := max(0, keyPos-65536)
			for j, attempts := i, 0; j >= start && attempts < 256; j-- {
				if data[j] == '{' {
					attempts++
					if acceptCardObject(data[j:], wanted, out) {
						break
					}
				}
			}
		}
		off = keyPos + 1
	}
}

func acceptCardObject(data []byte, wanted map[string]bool, out map[string]cardResult) bool {
	var c loadedCard
	decoder := json.NewDecoder(bytes.NewReader(data))
	if decoder.Decode(&c) != nil || !wanted[c.ID.String()] {
		return false
	}
	candidate := cardResult{Modified: c.Modified}
	switch {
	case len(c.Data.Items) > 0:
		candidate.Raw = string(data[:int(decoder.InputOffset())])
		candidate.Text = cardText(c.Data.Items)
		candidate.Complete = candidate.Text != "" && cardNodesComplete(c.Data.Items)
	default:
		var meeting loadedMeetingCard
		if json.Unmarshal(data[:int(decoder.InputOffset())], &meeting) == nil &&
			strings.TrimSpace(meeting.Title) != "" && strings.TrimSpace(meeting.SmartSummary) != "" &&
			meeting.Duration != "" {
			raw, err := json.Marshal(meeting)
			if err != nil {
				return false
			}
			parts := []string{"AI听记", "**" + strings.TrimSpace(meeting.Title) + "**"}
			var meta []string
			if meeting.Start > 0 {
				meta = append(meta, time.UnixMilli(meeting.Start).Local().Format("2006/01/02 15:04"))
			}
			meta = append(meta, "时长 "+strings.TrimSpace(meeting.Duration))
			if len(meta) > 0 {
				parts = append(parts, strings.Join(meta, "  "))
			}
			owner := strings.TrimSpace(meeting.Owner)
			if owner == "" {
				owner = strings.TrimSpace(meeting.Creator)
			}
			if owner != "" {
				parts = append(parts, "所有者："+owner)
			}
			parts = append(parts, strings.TrimSpace(meeting.SmartSummary))
			candidate.Raw = string(raw)
			candidate.Text = strings.Join(parts, "\n\n")
			candidate.Complete = meeting.Start > 0 && owner != ""
			break
		}
		var content loadedContentCard
		if json.Unmarshal(data[:int(decoder.InputOffset())], &content) == nil &&
			strings.TrimSpace(content.Config.Title) != "" && strings.TrimSpace(content.Content) != "" {
			raw, err := json.Marshal(content)
			if err != nil {
				return false
			}
			parts := []string{strings.TrimSpace(content.Config.Title)}
			if strings.TrimSpace(content.Config.TitleDescription) != "" {
				parts = append(parts, strings.TrimSpace(content.Config.TitleDescription))
			}
			parts = append(parts, strings.TrimSpace(content.Content))
			candidate.Raw = string(raw)
			candidate.Text = strings.Join(parts, "\n\n")
			candidate.Complete = true
			break
		}
		var login loadedLoginCard
		if json.Unmarshal(data[:int(decoder.InputOffset())], &login) == nil &&
			strings.TrimSpace(login.LoginTime) != "" && strings.TrimSpace(login.LoginDevice) != "" && strings.TrimSpace(login.LoginMethod) != "" {
			raw, err := json.Marshal(login)
			if err != nil {
				return false
			}
			candidate.Raw = string(raw)
			candidate.Text = "账号安全提醒\n\n登录时间：" + strings.TrimSpace(login.LoginTime) + "\n登录设备：" + strings.TrimSpace(login.LoginDevice) + "\n登录方式：" + strings.TrimSpace(login.LoginMethod)
			candidate.Complete = true
			break
		}
		var attendance loadedAttendanceResult
		if json.Unmarshal(data[:int(decoder.InputOffset())], &attendance) == nil &&
			attendance.CardTitle == "打卡结果" && strings.TrimSpace(attendance.Title) != "" && len(attendance.Items) > 0 {
			var lines []string
			for _, item := range attendance.Items {
				if strings.TrimSpace(item.Title) == "" || strings.TrimSpace(item.Text) == "" {
					return false
				}
				lines = append(lines, strings.TrimSpace(item.Title)+"："+strings.TrimSpace(item.Text))
			}
			raw, err := json.Marshal(attendance)
			if err != nil {
				return false
			}
			parts := []string{attendance.CardTitle, "**" + strings.TrimSpace(attendance.Title) + "**", strings.Join(lines, "\n")}
			if strings.TrimSpace(attendance.Today) != "" {
				parts = append(parts, strings.TrimSpace(attendance.Today))
			}
			candidate.Raw = string(raw)
			candidate.Text = strings.Join(parts, "\n\n")
			candidate.Complete = true
			break
		}
		var reminder loadedAttendanceReminder
		if json.Unmarshal(data[:int(decoder.InputOffset())], &reminder) == nil &&
			reminder.Title == "打卡提醒" && strings.TrimSpace(reminder.Subtitle) != "" &&
			strings.TrimSpace(reminder.Text) != "" {
			raw, err := json.Marshal(reminder)
			if err != nil {
				return false
			}
			parts := []string{reminder.Title, "**" + strings.TrimSpace(reminder.Subtitle) + "**", strings.TrimSpace(reminder.Text)}
			if strings.TrimSpace(reminder.SendTime) != "" {
				parts = append(parts, strings.TrimSpace(reminder.SendTime))
			}
			candidate.Raw = string(raw)
			candidate.Text = strings.Join(parts, "\n\n")
			candidate.Complete = true
			break
		}
		var calendar loadedCalendarCard
		if json.Unmarshal(data[:int(decoder.InputOffset())], &calendar) == nil &&
			calendar.Calendar != "" && strings.TrimSpace(calendar.Title) != "" && strings.TrimSpace(calendar.Desc) != "" {
			raw, err := json.Marshal(calendar)
			if err != nil {
				return false
			}
			candidate.Raw = string(raw)
			candidate.Text = strings.TrimSpace(calendar.Title) + "\n\n" + strings.TrimSpace(calendar.Desc)
			candidate.Complete = true
			break
		}
		var generic loadedGenericCard
		if json.Unmarshal(data[:int(decoder.InputOffset())], &generic) != nil {
			return false
		}
		title := firstNonEmpty(generic.Title, generic.CardTitle, generic.HeaderTitle)
		body := firstNonEmpty(generic.Summary, generic.Desc, generic.Content, generic.Text)
		var lines []string
		for _, item := range generic.ContentList {
			k, v := strings.TrimSpace(item.Title), strings.TrimSpace(item.Text)
			if k != "" && v != "" {
				lines = append(lines, k+"："+v)
			}
		}
		if title == "" || (body == "" && len(lines) == 0) {
			return false
		}
		raw, err := json.Marshal(generic)
		if err != nil {
			return false
		}
		parts := []string{title}
		if body != "" {
			parts = append(parts, body)
		}
		if len(lines) > 0 {
			parts = append(parts, strings.Join(lines, "\n"))
		}
		candidate.Raw = string(raw)
		candidate.Text = strings.Join(parts, "\n\n")
		candidate.Complete = false
	}
	old, ok := out[c.ID.String()]
	if !ok || candidate.Modified > old.Modified || (candidate.Modified == old.Modified && candidate.Complete && !old.Complete) {
		out[c.ID.String()] = candidate
	}
	return true
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func loadedCardTexts(ctx context.Context, items []item) map[string]string {
	results := loadedCards(ctx, items)
	out := map[string]string{}
	for id, c := range results {
		out[id] = c.Text
	}
	return out
}
