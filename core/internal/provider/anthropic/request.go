package anthropic

import (
	"bytes"
	"encoding/json"

	"github.com/bivlabs/biv/core/internal/provider"
)

type contentBlock struct {
	Raw       json.RawMessage `json:"-"`
	Type      string          `json:"type"`
	Text      *string         `json:"text,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   *string         `json:"content,omitempty"`
	IsError   bool            `json:"is_error,omitempty"`
	Thinking  string          `json:"thinking,omitempty"`
	Signature string          `json:"signature,omitempty"`
	Data      string          `json:"data,omitempty"`
	Source    *imageSource    `json:"source,omitempty"`
	Blocks    []contentBlock  `json:"-"`
}

type imageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

type wireMessage struct {
	Role    provider.Role  `json:"role"`
	Content []contentBlock `json:"content"`
}

type wireTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
}

type messageRequest struct {
	Model         string             `json:"model"`
	MaxTokens     int                `json:"max_tokens"`
	Stream        bool               `json:"stream"`
	System        []contentBlock     `json:"system,omitempty"`
	Messages      []wireMessage      `json:"messages"`
	Tools         []wireTool         `json:"tools,omitempty"`
	CacheControl  *cacheControl      `json:"cache_control,omitempty"`
	Compaction    *compactionRequest `json:"compaction,omitempty"`
	OutputConfig  *outputConfig      `json:"output_config,omitempty"`
	Thinking      *thinkingConfig    `json:"thinking,omitempty"`
	hasCompaction bool
}

type outputConfig struct {
	Effort string `json:"effort"`
}

type thinkingConfig struct {
	Type         string `json:"type"`
	BudgetTokens int    `json:"budget_tokens,omitempty"`
}

type compactionRequest struct {
	Type string `json:"type"`
}

type cacheControl struct {
	Type string `json:"type"`
	TTL  string `json:"ttl"`
}

func buildRequest(input provider.Input) (messageRequest, error) {
	request := messageRequest{Model: input.Model, MaxTokens: input.MaxTokens, Stream: true}
	if request.Model == "" || len(input.Messages) == 0 || request.MaxTokens < 1 || !input.Cache.Valid() {
		return request, provider.ErrInvalidInput
	}
	if input.Cache != provider.CacheProviderDefault {
		request.CacheControl = &cacheControl{Type: "ephemeral", TTL: "5m"}
	}
	if err := input.Reasoning.Validate(provider.Anthropic, request.MaxTokens); err != nil {
		return request, err
	}
	if input.Reasoning.Effort != "" {
		request.OutputConfig = &outputConfig{Effort: input.Reasoning.Effort}
	}
	if input.Reasoning.Thinking != "" {
		request.Thinking = &thinkingConfig{Type: input.Reasoning.Thinking, BudgetTokens: input.Reasoning.BudgetTokens}
	}
	if input.System != "" {
		request.System = append(request.System, contentBlock{Type: "text", Text: &input.System})
	}
	names := make(map[string]bool, len(input.Tools))
	for _, tool := range input.Tools {
		if tool.Name == "" || names[tool.Name] || !jsonObject(tool.Parameters) {
			return request, provider.ErrInvalidInput
		}
		names[tool.Name] = true
		request.Tools = append(request.Tools, wireTool{tool.Name, tool.Description, tool.Parameters})
	}
	if input.Credential.Mode == provider.APIKey && input.WorkWire().Offered {
		t := provider.WorkTool()
		request.Tools = append(request.Tools, wireTool{t.Name, t.Description, t.Parameters})
	}
	for _, message := range input.AnsweredResults(provider.HostedAsText(input.Messages, "")) {
		if message.Role != provider.User && len(message.Images) > 0 || message.Role != provider.ToolRole && len(message.ResultImages) > 0 {
			return request, provider.ErrInvalidInput
		}
		wire := wireMessage{Role: message.Role}
		if message.Role == provider.Assistant && message.Native != nil && message.Native.Provider == provider.Anthropic {
			for _, raw := range message.Native.Blocks {
				var block contentBlock
				if err := json.Unmarshal(raw, &block); err != nil {
					return request, provider.ErrInvalidInput
				}
				block.Raw = raw
				if block.Type == "compaction" {
					request.hasCompaction = true
				}
				wire.Content = append(wire.Content, block)
			}
			request.Messages = append(request.Messages, wire)
			continue
		}
		switch message.Role {
		case provider.User, provider.Assistant:
			if message.Role == provider.Assistant && message.Native == nil && message.Content == "" && len(message.ToolCalls) == 0 {
				continue
			}
			for _, ref := range message.Images {
				encoded, err := input.ImageBase64(ref)
				if err != nil {
					return request, err
				}
				wire.Content = append(wire.Content, contentBlock{Type: "image",
					Source: &imageSource{Type: "base64", MediaType: ref.MediaType, Data: encoded}})
			}
			if message.Content != "" {
				wire.Content = append(wire.Content, contentBlock{Type: "text", Text: &message.Content})
			}
			if message.Role == provider.User && len(message.ToolCalls) != 0 {
				return request, provider.ErrInvalidInput
			}
			for _, call := range message.ToolCalls {
				if call.ID == "" || call.Name == "" || !jsonObject(call.Arguments) {
					return request, provider.ErrInvalidInput
				}
				wire.Content = append(wire.Content, contentBlock{
					Type: "tool_use", ID: call.ID, Name: call.Name, Input: call.Arguments,
				})
			}
		case provider.ToolRole:
			if message.ToolCallID == "" || len(message.ToolCalls) != 0 {
				return request, provider.ErrInvalidInput
			}
			attached, note, err := input.ResultImages(message)
			if err != nil {
				return request, err
			}
			text := message.Content + note
			result := contentBlock{Type: "tool_result", ToolUseID: message.ToolCallID, Content: &text, IsError: message.IsError}
			if len(attached) > 0 {
				result.Content = nil
				if text != "" {
					result.Blocks = append(result.Blocks, contentBlock{Type: "text", Text: &text})
				}
				for _, ref := range attached {
					encoded, err := input.ImageBase64(ref)
					if err != nil {
						return request, err
					}
					result.Blocks = append(result.Blocks, contentBlock{Type: "image",
						Source: &imageSource{Type: "base64", MediaType: ref.MediaType, Data: encoded}})
				}
			}
			wire.Role = provider.User
			wire.Content = []contentBlock{result}
		default:
			return request, provider.ErrInvalidInput
		}
		if len(wire.Content) == 0 {
			return request, provider.ErrInvalidInput
		}
		last := len(request.Messages) - 1
		if last >= 0 && request.Messages[last].Role == wire.Role {
			request.Messages[last].Content = append(request.Messages[last].Content, wire.Content...)
		} else {
			request.Messages = append(request.Messages, wire)
		}
	}
	return request, nil
}

func (block contentBlock) MarshalJSON() ([]byte, error) {
	if block.Raw != nil {
		if block.Type == "thinking" {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(block.Raw, &fields); err != nil {
				return nil, err
			}
			if _, present := fields["thinking"]; !present {
				fields["thinking"] = json.RawMessage(`""`)
				return json.Marshal(fields)
			}
		}
		return block.Raw, nil
	}
	type wireBlock contentBlock
	if block.Blocks != nil {
		return json.Marshal(struct {
			wireBlock
			Content []contentBlock `json:"content"`
		}{wireBlock(block), block.Blocks})
	}
	if block.Type == "thinking" {
		return json.Marshal(struct {
			wireBlock
			Thinking string `json:"thinking"`
		}{wireBlock(block), block.Thinking})
	}
	return json.Marshal(wireBlock(block))
}

func jsonObject(raw []byte) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && trimmed[0] == '{' && json.Valid(trimmed)
}
