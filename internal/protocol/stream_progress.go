package protocol

import "encoding/json"

type ToolPreview struct {
	CallID    string          `json:"call_id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
	Bytes     int             `json:"bytes"`
	Truncated bool            `json:"truncated,omitempty"`
	Complete  bool            `json:"complete,omitempty"`
}

type CommandOutput struct {
	ToolCallID string `json:"tool_call_id"`
	Tail       string `json:"tail"`
	Bytes      int64  `json:"bytes"`
}
