package claudecode

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
)

type streamEvent struct {
	Type       string         `json:"type"`
	Subtype    string         `json:"subtype"`
	SessionID  string         `json:"session_id"`
	Model      string         `json:"model"`
	Message    *streamMessage `json:"message"`
	RateLimit  *rateLimit     `json:"rate_limit_info"`
	IsError    bool           `json:"is_error"`
	Result     string         `json:"result"`
	ModelUsage map[string]struct {
		ContextWindow int64 `json:"contextWindow"`
	} `json:"modelUsage"`
	APIErrorStatus    int             `json:"api_error_status"`
	IsAPIErrorMessage bool            `json:"is_api_error_message"`
	Error             string          `json:"error"`
	RequestID         string          `json:"request_id"`
	IsReplay          bool            `json:"isReplay"`
	Event             json.RawMessage `json:"event"`
	ParentToolUseID   string          `json:"parent_tool_use_id"`
}

type partialEvent struct {
	Type    string `json:"type"`
	Index   int    `json:"index"`
	Message *struct {
		ID string `json:"id"`
	} `json:"message"`
	ContentBlock *struct {
		Type string `json:"type"`
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"content_block"`
	Delta *struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		Thinking    string `json:"thinking"`
		PartialJSON string `json:"partial_json"`
	} `json:"delta"`
}

type partialBlock struct {
	kind, id string
	started  bool
}

func (r *run) partial(event streamEvent, emit func(string) error) error {
	var e partialEvent
	if event.ParentToolUseID != "" || json.Unmarshal(event.Event, &e) != nil {
		return nil
	}
	block := r.partials[e.Index]
	switch e.Type {
	case "message_start":
		r.partials = make(map[int]partialBlock)
		if e.Message != nil {
			r.messageID = e.Message.ID
		}
	case "content_block_start":
		if e.ContentBlock == nil {
			return nil
		}
		r.partials[e.Index] = partialBlock{kind: e.ContentBlock.Type, id: e.ContentBlock.ID}
		if e.ContentBlock.Type == "tool_use" {
			return r.report(provider.Progress{Kind: provider.ProgressToolCall, CallID: e.ContentBlock.ID,
				Name: strings.TrimPrefix(e.ContentBlock.Name, "mcp__biv__")})
		}
	case "content_block_delta":
		if e.Delta == nil {
			return nil
		}
		switch e.Delta.Type {
		case "text_delta":
			if e.Delta.Text == "" || emit == nil {
				return nil
			}
			text := e.Delta.Text
			if !block.started {
				block.started = true
				r.partials[e.Index] = block
				if r.emitted {
					text = "\n\n" + text
				}
			}
			r.streamed[r.messageID], r.emitted = true, true
			return emit(text)
		case "thinking_delta":
			return r.report(provider.Progress{Kind: provider.ProgressThinking, Text: e.Delta.Thinking})
		case "input_json_delta":
			if block.kind == "tool_use" && e.Delta.PartialJSON != "" {
				return r.report(provider.Progress{Kind: provider.ProgressToolCall, CallID: block.id, Text: e.Delta.PartialJSON})
			}
		}
	case "content_block_stop":
		if block.kind == "tool_use" {
			return r.report(provider.Progress{Kind: provider.ProgressToolCallDone, CallID: block.id})
		}
	}
	return nil
}

func (r *run) report(progress provider.Progress) error {
	if r.progress == nil {
		return nil
	}
	return r.progress(progress)
}

type streamMessage struct {
	ID      string          `json:"id"`
	Content json.RawMessage `json:"content"`
	Usage   *messageUsage   `json:"usage"`
}

type contentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

type messageUsage struct {
	Input      int64 `json:"input_tokens"`
	Output     int64 `json:"output_tokens"`
	CacheRead  int64 `json:"cache_read_input_tokens"`
	CacheWrite int64 `json:"cache_creation_input_tokens"`
}

type rateLimit struct {
	Status   string             `json:"status"`
	Type     string             `json:"rateLimitType"`
	Used     float64            `json:"utilization"`
	ResetsAt int64              `json:"resetsAt"`
	Windows  map[string]rateUse `json:"unifiedWindows"`
}

type rateUse struct {
	Used     float64 `json:"utilization"`
	ResetsAt int64   `json:"resetsAt"`
}

func (m *streamMessage) blocks() []contentBlock {
	var blocks []contentBlock
	if m == nil || json.Unmarshal(m.Content, &blocks) != nil {
		return nil
	}
	return blocks
}

func (u messageUsage) usage() provider.Usage {
	total := u.Input + u.CacheRead + u.CacheWrite
	return provider.Usage{Known: true, InputTokens: u.Input, OutputTokens: u.Output,
		CacheReadTokens: u.CacheRead, CacheWriteTokens: u.CacheWrite,
		Normalized: &provider.TokenUsage{TotalInputTokens: &total, OrdinaryInputTokens: &u.Input,
			CacheReadTokens: &u.CacheRead, CacheWriteTokens: &u.CacheWrite, OutputTokens: &u.Output}}
}

func (r *rateLimit) quota() *provider.Quota {
	if r == nil {
		return nil
	}
	windows := r.Windows
	if len(windows) == 0 && r.Type != "" {
		windows = map[string]rateUse{r.Type: {Used: r.Used, ResetsAt: r.ResetsAt}}
	}
	var quota provider.Quota
	for name, use := range windows {
		if use.Used < 0 {
			continue
		}
		window := provider.QuotaWindow{Name: name, UsedPercent: min(use.Used*100, 100)}
		switch {
		case name == "five_hour":
			window.Minutes = 300
		case strings.HasPrefix(name, "seven_day"):
			window.Minutes = 7 * 24 * 60
		}
		if use.ResetsAt > 0 {
			window.ResetAt = time.Unix(use.ResetsAt, 0).UTC()
		}
		quota.Windows = append(quota.Windows, window)
	}
	if len(quota.Windows) == 0 {
		return nil
	}
	slices.SortFunc(quota.Windows, func(a, b provider.QuotaWindow) int { return strings.Compare(a.Name, b.Name) })
	return &quota
}
