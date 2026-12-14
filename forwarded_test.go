package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vmihailenco/msgpack/v5"
)

func TestForwardedRecordFromStoredMessage(t *testing.T) {
	db, err := openStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, statement := range []string{
		`INSERT INTO conversations(id,name,kind) VALUES('c','项目群','群聊'),('other','其他群','群聊')`,
		`INSERT INTO messages(key,conversation_id,sender,timestamp,body,content_type) VALUES('m','c','转发者',1760000000001,'旧版本只存了标题',1500)`,
		`INSERT INTO messages(key,conversation_id,sender,timestamp,body,content_type) VALUES('cal','c','日历助手',1760000000002,'日程评论'||char(10)||char(10)||'会议推迟十五分钟',2950)`,
	} {
		if _, err = db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	packed, err := msgpack.Marshal(map[int]any{
		3: map[int]any{1: uint64(2001234567), 2: 0},
		6: uint64(1760000000000),
		7: map[int]any{1: 1, 2: map[int]any{1: "原始消息正文\n第二行", 3: []any{}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(packed)
	raw := `{"attachments":[{"type":101,"extension":"{\"title\":\"项目的聊天记录\",\"summary\":\"发送者：原始消息\"}"},{"type":1,"extension":{"senderName":"发送者","message":"` + encoded + `"}},{"type":1,"extension":{"senderName":"另一人","message":"invalid"}}]}`
	if _, err = db.Exec(`INSERT INTO message_source VALUES('m',?,'')`, raw); err != nil {
		t.Fatal(err)
	}
	page, err := sqlMessages(db, "c", "", "m", 10)
	if err != nil || len(page.Messages) != 2 || page.Messages[0].Key != "cal" ||
		page.Messages[1].Key != "m" || page.Messages[1].Body != "项目的聊天记录" ||
		page.Messages[1].ForwardedSummary != "发送者：原始消息" {
		t.Fatalf("unexpected message page: %+v, %v", page, err)
	}
	handler := webHandler(nil, db, "")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:52745/api/forwarded?id=c&key=m", nil))
	var record forwardedRecord
	if err = json.Unmarshal(response.Body.Bytes(), &record); response.Code != http.StatusOK || err != nil ||
		len(record.Messages) != 2 || record.Messages[0] != (forwardedMessage{
		Sender: "发送者", SenderID: "2001234567", Timestamp: 1760000000000, Body: "原始消息正文\n第二行",
	}) || record.Messages[1].Body == "" {
		t.Fatalf("unexpected forwarded record: %+v, status=%d, err=%v", record, response.Code, err)
	}
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:52745/api/forwarded?id=other&key=m", nil))
	if response.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for another conversation, got %d", response.Code)
	}

	const list = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	const query = `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"query_messages","arguments":{"conversation_id":"c"}}}`
	const detail = `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_forwarded_record","arguments":{"conversation_id":"c","key":"m"}}}`
	const wrongConversation = `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"get_forwarded_record","arguments":{"conversation_id":"other","key":"m"}}}`
	var out bytes.Buffer
	if err := serveMCPStdio(db, strings.NewReader(list+"\n"+query+"\n"+detail+"\n"+wrongConversation+"\n"), &out); err != nil {
		t.Fatal(err)
	}
	type rpcResult struct {
		Result struct {
			Structured json.RawMessage `json:"structuredContent"`
			IsError    bool            `json:"isError"`
		} `json:"result"`
	}
	decoder := json.NewDecoder(&out)
	var definitions struct {
		Result struct{ Tools []mcpToolDef } `json:"result"`
	}
	if err := decoder.Decode(&definitions); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, tool := range definitions.Result.Tools {
		found = found || tool.Name == "get_forwarded_record"
	}
	if !found {
		t.Fatal("the MCP client cannot discover get_forwarded_record")
	}
	var queried, expanded, denied rpcResult
	for _, result := range []*rpcResult{&queried, &expanded, &denied} {
		if err := decoder.Decode(result); err != nil {
			t.Fatal(err)
		}
	}
	var serviceList messageQueryResult
	if err := json.Unmarshal(queried.Result.Structured, &serviceList); err != nil || len(serviceList.Messages) != 2 ||
		!strings.Contains(serviceList.Messages[0].Body, "会议推迟十五分钟") ||
		serviceList.Messages[1].ContentType != forwardedContentType || serviceList.Messages[1].ForwardedSummary != record.Summary {
		t.Fatalf("unexpected MCP query: %+v, %v", serviceList, err)
	}
	var expandedRecord forwardedRecord
	if err := json.Unmarshal(expanded.Result.Structured, &expandedRecord); err != nil ||
		len(expandedRecord.Messages) != 2 || expandedRecord.Messages[0] != record.Messages[0] {
		t.Fatalf("unexpected MCP details: %+v, %v", expandedRecord, err)
	}
	if !denied.Result.IsError || denied.Result.Structured != nil {
		t.Fatal("MCP accepted a message key from a different conversation")
	}
}
