package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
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
		for _, key := range [][]byte{[]byte(`"sourceUrl"`), []byte(`"dataContent"`), []byte(`"CARD_INSTANCE_ID"`)} {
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
			bytes.HasPrefix(data[keyPos:], []byte(`"CARD_INSTANCE_ID"`)) {
			// The first property may vary; try nearby enclosing objects, bounded
			// so unrelated client data cannot trigger an unbounded search.
			start := max(0, keyPos-4096)
			for j, attempts := i, 0; j >= start && attempts < 64; j-- {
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
		var calendar loadedCalendarCard
		if json.Unmarshal(data[:int(decoder.InputOffset())], &calendar) != nil ||
			calendar.Calendar == "" || strings.TrimSpace(calendar.Title) == "" || strings.TrimSpace(calendar.Desc) == "" {
			return false
		}
		// Calendar cards carry their text directly. Cache only the fields
		// needed to rebuild the message, without the client's action data.
		raw, err := json.Marshal(calendar)
		if err != nil {
			return false
		}
		candidate.Raw = string(raw)
		candidate.Text = strings.TrimSpace(calendar.Title) + "\n\n" + strings.TrimSpace(calendar.Desc)
		candidate.Complete = true
	}
	old, ok := out[c.ID.String()]
	if !ok || candidate.Modified > old.Modified || (candidate.Modified == old.Modified && candidate.Complete && !old.Complete) {
		out[c.ID.String()] = candidate
	}
	return true
}

func loadedCardTexts(ctx context.Context, items []item) map[string]string {
	results := loadedCards(ctx, items)
	out := map[string]string{}
	for id, c := range results {
		out[id] = c.Text
	}
	return out
}
