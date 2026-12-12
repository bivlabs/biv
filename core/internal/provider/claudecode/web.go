package claudecode

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
)

const (
	webSearchTool = "WebSearch"
	webFetchTool  = "WebFetch"
)

type webUse struct {
	reserve func(string) error
	mu      sync.Mutex
	tools   []string
	limit   int
	used    int
}

func (w *webUse) permit(arguments json.RawMessage) toolReply {
	var ask struct {
		Tool  string          `json:"tool_name"`
		Input json.RawMessage `json:"input"`
	}
	deny := func(message string) toolReply {
		data, _ := json.Marshal(map[string]string{"behavior": "deny", "message": message})
		return toolReply{text: string(data)}
	}
	if json.Unmarshal(arguments, &ask) != nil || !slices.Contains(w.tools, ask.Tool) || !json.Valid(ask.Input) {
		return deny("This tool is not offered in this run.")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.used >= w.limit {
		return deny(fmt.Sprintf("This run used its %d web searches and page reads.", w.limit))
	}
	if w.reserve != nil {
		if err := w.reserve(ask.Tool); err != nil {
			return deny(err.Error())
		}
	}
	w.used++
	data, err := json.Marshal(map[string]any{"behavior": "allow", "updatedInput": ask.Input})
	if err != nil {
		return deny("This tool call could not be allowed.")
	}
	return toolReply{text: string(data)}
}

func (b contentBlock) input() json.RawMessage {
	if strings.HasPrefix(strings.TrimSpace(string(b.Input)), "{") && json.Valid(b.Input) {
		return b.Input
	}
	return json.RawMessage(`{}`)
}

func (b contentBlock) resultText() string {
	var text string
	if json.Unmarshal(b.Content, &text) == nil {
		return text
	}
	var blocks []contentBlock
	if json.Unmarshal(b.Content, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, block := range blocks {
		if block.Type == "text" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n")
}
