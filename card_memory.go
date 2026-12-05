package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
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
		} else if bytes.HasPrefix(data[keyPos:], []byte(`"dataContent"`)) {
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
	if decoder.Decode(&c) != nil || !wanted[c.ID.String()] || len(c.Data.Items) == 0 {
		return false
	}
	text := cardText(c.Data.Items)
	candidate := cardResult{Raw: string(data[:int(decoder.InputOffset())]), Modified: c.Modified, Text: text, Complete: text != "" && cardNodesComplete(c.Data.Items)}
	old, ok := out[c.ID.String()]
	if !ok || candidate.Modified > old.Modified || (candidate.Modified == old.Modified && candidate.Complete && !old.Complete) {
		out[c.ID.String()] = candidate
	}
	return true
}

type memoryRegion struct {
	Base, AllocationBase           uintptr
	AllocationProtect              uint32
	padding                        uint32
	Size                           uintptr
	State, Protect, Type, padding2 uint32
}

// The client does not persist these cards in the message database. Scan readable
// process memory in bounded chunks; inaccessible pages and exited clients are skipped.
func loadedCardTexts(ctx context.Context, items []item) map[string]string {
	results := loadedCards(ctx, items)
	out := map[string]string{}
	for id, c := range results {
		out[id] = c.Text
	}
	return out
}

func loadedCards(ctx context.Context, items []item) map[string]cardResult {
	wanted := map[string]bool{}
	for _, x := range items {
		if x.kind == 2950 {
			if id := cardInstanceID(x.raw); id != "" {
				wanted[id] = true
			}
		}
	}
	out := map[string]cardResult{}
	if len(wanted) == 0 {
		return out
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return out
	}
	defer windows.CloseHandle(snap)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if windows.Process32First(snap, &entry) != nil {
		return out
	}
	query := windows.NewLazySystemDLL("kernel32.dll").NewProc("VirtualQueryEx")
	for {
		if strings.EqualFold(windows.UTF16ToString(entry.ExeFile[:]), "DingTalk.exe") {
			h, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION|windows.PROCESS_VM_READ, false, entry.ProcessID)
			if err == nil {
				scanCardMemory(ctx, h, query, wanted, out)
				windows.CloseHandle(h)
			}
		}
		if ctx.Err() != nil || windows.Process32Next(snap, &entry) != nil {
			break
		}
	}
	return out
}

func scanCardMemory(ctx context.Context, h windows.Handle, query *windows.LazyProc, wanted map[string]bool, out map[string]cardResult) {
	const chunk = 1024 * 1024
	const overlap = 1024 * 1024
	window := make([]byte, chunk+overlap)
	var pos uintptr
	for ctx.Err() == nil {
		var region memoryRegion
		n, _, _ := query.Call(uintptr(h), pos, uintptr(unsafe.Pointer(&region)), unsafe.Sizeof(region))
		if n == 0 {
			return
		}
		end := region.Base + region.Size
		if end <= pos {
			return
		}
		if region.State == 0x1000 && region.Protect&0x101 == 0 {
			tailSize := 0
			for p := region.Base; p < end && ctx.Err() == nil; {
				size := min(uintptr(chunk), end-p)
				var got uintptr
				if size > 0 && windows.ReadProcessMemory(h, p, &window[tailSize], size, &got) == nil && got > 0 {
					data := window[:tailSize+int(got)]
					findCardObjects(data, wanted, out)
					tailSize = min(overlap, len(data))
					copy(window[:tailSize], data[len(data)-tailSize:])
				} else {
					tailSize = 0
				}
				p += size
			}
		}
		pos = end
	}
}
