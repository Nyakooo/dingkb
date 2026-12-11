package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/vmihailenco/msgpack/v5"
)

const forwardedContentType = 1500

type forwardedAttachment struct {
	Kind      int             `json:"type"`
	Extension json.RawMessage `json:"extension"`
}

type forwardedRecord struct {
	Title    string             `json:"title"`
	Summary  string             `json:"summary"`
	Messages []forwardedMessage `json:"messages"`
}

func readForwardedRecord(ctx context.Context, db *sql.DB, conversationID, key string) (forwardedRecord, error) {
	var title, raw string
	err := db.QueryRowContext(ctx, `SELECT m.body,coalesce(s.raw_content,'') FROM messages m LEFT JOIN message_source s ON s.message_key=m.key WHERE m.key=? AND m.conversation_id=? AND m.content_type=?`, key, conversationID, forwardedContentType).Scan(&title, &raw)
	if err != nil {
		return forwardedRecord{}, err
	}
	return parseForwardedRecord(raw, title), nil
}

type forwardedMessage struct {
	Sender    string `json:"sender"`
	SenderID  string `json:"sender_id,omitempty"`
	Timestamp int64  `json:"timestamp,omitempty"`
	Body      string `json:"body"`
	Markdown  bool   `json:"markdown,omitempty"`
}

func forwardedAttachments(raw string) []forwardedAttachment {
	var content struct {
		Attachments []forwardedAttachment `json:"attachments"`
	}
	if json.Unmarshal([]byte(raw), &content) != nil {
		return nil
	}
	return content.Attachments
}

func (a forwardedAttachment) fields(target any) error {
	raw := a.Extension
	var encoded string
	if len(raw) > 0 && raw[0] == '"' && json.Unmarshal(raw, &encoded) == nil {
		raw = []byte(encoded)
	}
	return json.Unmarshal(raw, target)
}

func forwardedPreview(attachments []forwardedAttachment, fallback string) forwardedRecord {
	record := forwardedRecord{Title: fallback}
	for _, a := range attachments {
		if a.Kind != 101 {
			continue
		}
		var header struct{ Title, Summary string }
		if a.fields(&header) == nil {
			if title := strings.TrimSpace(header.Title); title != "" {
				record.Title = title
			}
			record.Summary = strings.TrimSpace(header.Summary)
			break
		}
	}
	return record
}

func parseForwardedRecord(raw, fallback string) forwardedRecord {
	attachments := forwardedAttachments(raw)
	record := forwardedPreview(attachments, fallback)
	record.Messages = []forwardedMessage{}
	for _, a := range attachments {
		if a.Kind == 101 {
			continue
		}
		var fields struct {
			SenderName string `json:"senderName"`
			Message    string `json:"message"`
		}
		if a.fields(&fields) != nil || fields.Message == "" {
			continue
		}
		message := decodeForwardedMessage(a.Kind, fields.Message)
		message.Sender = strings.TrimSpace(fields.SenderName)
		if message.Sender == "" {
			message.Sender = "未知发送者"
		}
		message.Markdown = a.Kind == 102 || a.Kind == 1200 || a.Kind == 1201 || a.Kind == 1202
		if strings.TrimSpace(message.Body) == "" {
			message.Body = "当前记录缺少可显示的正文"
		}
		record.Messages = append(record.Messages, message)
	}
	return record
}

// DingTalk stores each forwarded entry as a base64-encoded MessagePack map.
// Read the sender, timestamp and content without exposing the original payload.
func decodeForwardedMessage(kind int, encoded string) forwardedMessage {
	var message forwardedMessage
	var envelope, content map[int]msgpack.RawMessage
	wire, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || msgpack.Unmarshal(wire, &envelope) != nil ||
		msgpack.Unmarshal(envelope[7], &content) != nil {
		return message
	}
	var sender map[int]msgpack.RawMessage
	if msgpack.Unmarshal(envelope[3], &sender) == nil {
		var uid int64
		if msgpack.Unmarshal(sender[1], &uid) == nil && uid > 0 {
			message.SenderID = strconv.FormatInt(uid, 10)
		}
	}
	_ = msgpack.Unmarshal(envelope[6], &message.Timestamp)
	var contentKind int
	if msgpack.Unmarshal(content[1], &contentKind) == nil && contentKind != 0 {
		kind = contentKind
	}
	var text string
	var textContent map[int]msgpack.RawMessage
	if msgpack.Unmarshal(content[2], &textContent) == nil {
		_ = msgpack.Unmarshal(textContent[1], &text)
		var mentions map[string]string
		_ = msgpack.Unmarshal(content[8], &mentions)
		text = resolveAtMentions(text, "", mentions)
	}
	packedAttachments := bytes.NewReader(content[7])
	decoder := msgpack.NewDecoder(packedAttachments)
	count, err := decoder.DecodeArrayLen()
	if err != nil || count > packedAttachments.Len() {
		count = 0
	}
	var attachments []map[string]any
	var firstExtension map[string]string
	for i := 0; i < count; i++ {
		var packed map[int]msgpack.RawMessage
		if decoder.Decode(&packed) != nil {
			break
		}
		var url string
		_ = msgpack.Unmarshal(packed[2], &url)
		var fields map[string]msgpack.RawMessage
		_ = msgpack.Unmarshal(packed[6], &fields)
		extension := make(map[string]string, len(fields))
		for key, raw := range fields {
			var value string
			if msgpack.Unmarshal(raw, &value) == nil && value != "" {
				extension[key] = value
			}
		}
		attachments = append(attachments, map[string]any{"url": url, "extension": extension})
		if i == 0 {
			firstExtension = extension
		}
	}
	raw, _ := json.Marshal(map[string]any{"text": text, "attachments": attachments})
	body := messageText(kind, string(raw))
	if kind == 501 {
		for _, key := range []string{"f_name", "fileName"} {
			if firstExtension[key] != "" {
				message.Body = "[文件] " + firstExtension[key]
				return message
			}
		}
	}
	if body == "" && kind != 1 {
		body = "[消息类型 " + strconv.Itoa(kind) + "]"
	}
	message.Body = body
	return message
}
