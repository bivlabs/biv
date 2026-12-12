package claudecode

import (
	"bufio"
	"encoding/json"
	"io"
	"sync"

	"github.com/bivlabs/biv/core/internal/provider"
)

const permissionTool = "permission_prompt"

const maxResultChars = 500_000

const servedProtocolVersion = "2025-06-18"

var _ provider.ToolResultLimiter = (*Client)(nil)

func (*Client) MaxToolResultBytes() int { return maxResultChars }

type rpcMessage struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type mcpTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
	Meta        map[string]any  `json:"_meta,omitempty"`
}

type mcpContent struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

func serveMCP(conn io.ReadWriter, tools []provider.Tool, call func(id, name string, arguments json.RawMessage) toolReply,
	permit func(json.RawMessage) toolReply) error {
	var write sync.Mutex
	send := func(message rpcMessage) {
		message.Version = "2.0"
		data, err := json.Marshal(message)
		if err != nil {
			return
		}
		write.Lock()
		defer write.Unlock()
		_, _ = conn.Write(append(data, '\n'))
	}
	offered := []mcpTool{{Name: permissionTool, Description: "Answers permission requests.",
		InputSchema: json.RawMessage(`{"type":"object","additionalProperties":true}`)}}
	for _, tool := range tools {
		offered = append(offered, mcpTool{tool.Name, tool.Description, tool.Parameters,
			map[string]any{"anthropic/maxResultSizeChars": maxResultChars}})
	}
	reader := bufio.NewReaderSize(conn, 64<<10)
	for {
		line, err := reader.ReadBytes('\n')
		var request rpcMessage
		if len(line) > 0 && json.Unmarshal(line, &request) == nil && request.ID != nil {
			switch request.Method {
			case "initialize":
				send(rpcMessage{ID: request.ID, Result: map[string]any{"protocolVersion": servedProtocolVersion,
					"capabilities": map[string]any{"tools": map[string]any{}},
					"serverInfo":   map[string]string{"name": "biv", "version": "1"}}})
			case "ping":
				send(rpcMessage{ID: request.ID, Result: map[string]any{}})
			case "tools/list":
				send(rpcMessage{ID: request.ID, Result: map[string]any{"tools": offered}})
			case "tools/call":
				var params struct {
					Name      string          `json:"name"`
					Arguments json.RawMessage `json:"arguments"`
					Meta      struct {
						ToolUseID string `json:"claudecode/toolUseId"`
					} `json:"_meta"`
				}
				if json.Unmarshal(request.Params, &params) != nil || params.Name == "" {
					send(rpcMessage{ID: request.ID, Error: &rpcError{-32602, "invalid tool call"}})
					break
				}
				go func(id json.RawMessage) {
					var reply toolReply
					if params.Name == permissionTool {
						reply = permit(params.Arguments)
					} else {
						reply = call(params.Meta.ToolUseID, params.Name, params.Arguments)
					}
					content := append([]mcpContent{{Type: "text", Text: reply.text}}, reply.images...)
					send(rpcMessage{ID: id, Result: map[string]any{"content": content, "isError": reply.failed}})
				}(request.ID)
			default:
				send(rpcMessage{ID: request.ID, Error: &rpcError{-32601, "method not found"}})
			}
		}
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}
