package main

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
)

const mcpProtocolVersion = "2025-03-26"

type mcpRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type mcpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type mcpResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *mcpError       `json:"error,omitempty"`
}

type mcpToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

func mcpToolDefinitions() []mcpToolDef {
	return []mcpToolDef{
		{
			Name:        "list_conversations",
			Description: "列出或搜索本地钉钉会话（群聊/单聊），返回会话 ID、名称、消息数与最近摘要。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"kind":  map[string]any{"type": "string", "enum": []string{"all", "group", "direct"}, "default": "all", "description": "会话类型：all(全部) / group(群聊) / direct(单聊)"},
					"q":     map[string]any{"type": "string", "description": "按会话名称模糊过滤"},
					"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 200, "default": 50, "description": "返回数量上限，默认 50，最大 200"},
				},
			},
		},
		{
			Name:        "query_messages",
			Description: "按会话、发送人、正文关键词或时间查询本地钉钉聊天记录。已同步的日历评论在 body 中。合并转发的 content_type 为 1500，可用 get_forwarded_record 读取内层消息。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"conversation_id": map[string]any{"type": "string", "description": "精确会话 ID"},
					"conversation":    map[string]any{"type": "string", "description": "会话名称模糊匹配"},
					"kind":            map[string]any{"type": "string", "enum": []string{"all", "group", "direct"}, "description": "会话类型：group(群聊) 或 direct(单聊)"},
					"sender":          map[string]any{"type": "string", "description": "发送人姓名/昵称模糊匹配"},
					"sender_id":       map[string]any{"type": "string", "description": "精确发送人 UID"},
					"q":               map[string]any{"type": "string", "description": "消息正文关键词（>=3 字符自动使用 FTS5 索引）"},
					"since":           map[string]any{"type": "string", "description": "起始时间：相对时间（30m/24h/7d/2w）、YYYY-MM-DD、RFC3339 或时间戳；留空不限"},
					"until":           map[string]any{"type": "string", "description": "截止时间，格式同 since"},
					"include_notice":  map[string]any{"type": "boolean", "default": false, "description": "是否包含系统通知，默认 false"},
					"limit":           map[string]any{"type": "integer", "minimum": 1, "maximum": 200, "default": 50, "description": "返回条数上限，默认 50，最大 200"},
					"order":           map[string]any{"type": "string", "enum": []string{"desc", "asc"}, "default": "desc", "description": "排序：desc（最新在前，默认）或 asc（时间正序）"},
				},
			},
		},
		{
			Name:        "get_forwarded_record",
			Description: "展开一条合并转发的聊天记录，返回标题、摘要和原始消息的发送者、UID、毫秒时间戳及正文。conversation_id 和 key 来自消息查询结果。",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"conversation_id", "key"},
				"properties": map[string]any{
					"conversation_id": map[string]any{"type": "string", "description": "外层转发消息所在的会话 ID"},
					"key":             map[string]any{"type": "string", "description": "外层转发消息的 key"},
				},
			},
		},
		{
			Name:        "get_person_recent_messages",
			Description: "获取某个人的近期聊天信息（支持查看与该人的单聊、其在群聊中的发言，或全部范围）。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":      map[string]any{"type": "string", "description": "联系人姓名或昵称（模糊匹配；与 sender_id 至少填一个）"},
					"sender_id": map[string]any{"type": "string", "description": "精确发送人 UID（可选，与 name 至少填一个）"},
					"scope":     map[string]any{"type": "string", "enum": []string{"all", "direct", "group"}, "default": "all", "description": "范围：all（默认，单聊+群聊发言）/ direct（仅单聊）/ group（仅群聊发言）"},
					"since":     map[string]any{"type": "string", "description": "起始时间（可选，如 24h、7d、30d、YYYY-MM-DD；留空按最新返回不限时间）"},
					"until":     map[string]any{"type": "string", "description": "截止时间（可选）"},
					"q":         map[string]any{"type": "string", "description": "可选关键词过滤"},
					"limit":     map[string]any{"type": "integer", "minimum": 1, "maximum": 200, "default": 50, "description": "返回条数上限，默认 50，最大 200"},
					"order":     map[string]any{"type": "string", "enum": []string{"asc", "desc"}, "default": "asc", "description": "排序：asc（默认，时间正序方便阅读）或 desc（最新在前）"},
				},
			},
		},
		{
			Name:        "get_group_recent_messages",
			Description: "获取某个群组的近期聊天信息，可进一步按发送人、关键词与时间窗口过滤。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":            map[string]any{"type": "string", "description": "群名称（模糊匹配；与 conversation_id 至少填一个）"},
					"conversation_id": map[string]any{"type": "string", "description": "精确群会话 ID（可选，与 name 至少填一个）"},
					"sender":          map[string]any{"type": "string", "description": "按群内某位发送人过滤（可选）"},
					"since":           map[string]any{"type": "string", "description": "起始时间（可选，如 24h、7d、30d、YYYY-MM-DD；留空按最新返回不限时间）"},
					"until":           map[string]any{"type": "string", "description": "截止时间（可选）"},
					"q":               map[string]any{"type": "string", "description": "可选关键词过滤"},
					"limit":           map[string]any{"type": "integer", "minimum": 1, "maximum": 200, "default": 50, "description": "返回条数上限，默认 50，最大 200"},
					"order":           map[string]any{"type": "string", "enum": []string{"asc", "desc"}, "default": "asc", "description": "排序：asc（默认，时间正序方便阅读）或 desc（最新在前）"},
				},
			},
		},
	}
}

func mcpToolResult(payload any, isErr bool) map[string]any {
	b, err := json.MarshalIndent(payload, "", "  ")
	text := string(b)
	if err != nil {
		text = fmt.Sprint(payload)
	}
	res := map[string]any{
		"content": []map[string]any{
			{"type": "text", "text": text},
		},
		"isError": isErr,
	}
	if !isErr {
		res["structuredContent"] = payload
	}
	return res
}

func handleMCPCallTool(db *sql.DB, rawParams json.RawMessage) (any, *mcpError) {
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(rawParams, &params); err != nil || params.Name == "" {
		return nil, &mcpError{Code: -32602, Message: "invalid tools/call params"}
	}
	args := params.Arguments
	if len(args) == 0 {
		args = []byte("{}")
	}

	switch params.Name {
	case "list_conversations":
		var in struct {
			Kind  string `json:"kind"`
			Query string `json:"q"`
			Limit int    `json:"limit"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return mcpToolResult(map[string]string{"error": "参数格式错误: " + err.Error()}, true), nil
		}
		items, err := serviceListConversations(db, in.Kind, in.Query, in.Limit)
		if err != nil {
			return mcpToolResult(map[string]string{"error": err.Error()}, true), nil
		}
		return mcpToolResult(map[string]any{"conversations": items, "count": len(items)}, false), nil

	case "query_messages":
		var in messageQuery
		if err := json.Unmarshal(args, &in); err != nil {
			return mcpToolResult(map[string]string{"error": "参数格式错误: " + err.Error()}, true), nil
		}
		res, err := serviceQueryMessages(db, in)
		if err != nil {
			return mcpToolResult(map[string]string{"error": err.Error()}, true), nil
		}
		return mcpToolResult(res, false), nil

	case "get_forwarded_record":
		var in struct {
			ConversationID string `json:"conversation_id"`
			Key            string `json:"key"`
		}
		if err := json.Unmarshal(args, &in); err != nil || strings.TrimSpace(in.ConversationID) == "" || strings.TrimSpace(in.Key) == "" {
			return mcpToolResult(map[string]string{"error": "请提供 conversation_id 和 key"}, true), nil
		}
		record, err := readForwardedRecord(context.Background(), db, in.ConversationID, in.Key)
		if err == sql.ErrNoRows {
			return mcpToolResult(map[string]string{"error": "该会话中未找到对应的合并转发消息"}, true), nil
		}
		if err != nil {
			return mcpToolResult(map[string]string{"error": "读取转发记录失败"}, true), nil
		}
		return mcpToolResult(record, false), nil

	case "get_person_recent_messages":
		var in struct {
			Name     string `json:"name"`
			SenderID string `json:"sender_id"`
			Scope    string `json:"scope"`
			Since    string `json:"since"`
			Until    string `json:"until"`
			Query    string `json:"q"`
			Order    string `json:"order"`
			Limit    int    `json:"limit"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return mcpToolResult(map[string]string{"error": "参数格式错误: " + err.Error()}, true), nil
		}
		if strings.TrimSpace(in.Order) == "" {
			in.Order = "asc"
		}
		res, err := servicePersonRecent(db, in.Name, in.SenderID, in.Scope, in.Since, in.Until, in.Query, in.Order, in.Limit)
		if err != nil {
			return mcpToolResult(map[string]string{"error": err.Error()}, true), nil
		}
		return mcpToolResult(res, false), nil

	case "get_group_recent_messages":
		var in struct {
			Name           string `json:"name"`
			ConversationID string `json:"conversation_id"`
			Sender         string `json:"sender"`
			Since          string `json:"since"`
			Until          string `json:"until"`
			Query          string `json:"q"`
			Order          string `json:"order"`
			Limit          int    `json:"limit"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return mcpToolResult(map[string]string{"error": "参数格式错误: " + err.Error()}, true), nil
		}
		if strings.TrimSpace(in.Order) == "" {
			in.Order = "asc"
		}
		res, err := serviceGroupRecent(db, in.Name, in.ConversationID, in.Sender, in.Since, in.Until, in.Query, in.Order, in.Limit)
		if err != nil {
			return mcpToolResult(map[string]string{"error": err.Error()}, true), nil
		}
		return mcpToolResult(res, false), nil

	default:
		return nil, &mcpError{Code: -32601, Message: "unknown tool: " + params.Name}
	}
}

// dispatchMCP 处理单条 MCP JSON-RPC 2.0 请求；对于无需响应的通知返回 nil。
func dispatchMCP(db *sql.DB, req mcpRequest) *mcpResponse {
	if req.Method == "" {
		return &mcpResponse{JSONRPC: "2.0", ID: req.ID, Error: &mcpError{Code: -32600, Message: "missing method"}}
	}
	// JSON-RPC 通知（无 id）不返回响应体。
	if strings.HasPrefix(req.Method, "notifications/") && (len(req.ID) == 0 || string(req.ID) == "null") {
		return nil
	}
	switch req.Method {
	case "initialize":
		return &mcpResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": mcpProtocolVersion,
				"capabilities": map[string]any{
					"tools": map[string]any{"listChanged": false},
				},
				"serverInfo": map[string]any{
					"name":    "dingkb",
					"version": "1.0.0",
				},
			},
		}
	case "ping":
		return &mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}
	case "tools/list":
		return &mcpResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"tools": mcpToolDefinitions()},
		}
	case "tools/call":
		res, rpcErr := handleMCPCallTool(db, req.Params)
		if rpcErr != nil {
			return &mcpResponse{JSONRPC: "2.0", ID: req.ID, Error: rpcErr}
		}
		return &mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: res}
	default:
		return &mcpResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &mcpError{Code: -32601, Message: "method not found: " + req.Method},
		}
	}
}

func handleMCPHTTP(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	if r.Method != "POST" {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	var req mcpRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(mcpResponse{
			JSONRPC: "2.0",
			Error:   &mcpError{Code: -32700, Message: "parse error: " + err.Error()},
		})
		return
	}
	resp := dispatchMCP(db, req)
	if resp == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(resp)
}

func runMCPStdio() error {
	c, err := loadConfig()
	if err != nil {
		return err
	}
	db, err := openStore(c.Root)
	if err != nil {
		return err
	}
	defer db.Close()
	return serveMCPStdio(db, os.Stdin, os.Stdout)
}

func serveMCPStdio(db *sql.DB, in io.Reader, out io.Writer) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 4096), 4*1024*1024)
	enc := json.NewEncoder(out)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req mcpRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = enc.Encode(mcpResponse{
				JSONRPC: "2.0",
				Error:   &mcpError{Code: -32700, Message: "parse error: " + err.Error()},
			})
			continue
		}
		if resp := dispatchMCP(db, req); resp != nil {
			if err := enc.Encode(resp); err != nil {
				return err
			}
		}
	}
	return scanner.Err()
}
