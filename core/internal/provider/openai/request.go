package openai

import (
	"encoding/json"
	"strings"

	"github.com/bivlabs/biv/core/internal/provider"
)

type request struct {
	Model           string            `json:"model"`
	Instructions    string            `json:"instructions"`
	Input           []inputItem       `json:"input"`
	Tools           []tool            `json:"tools,omitempty"`
	Stream          bool              `json:"stream"`
	Store           bool              `json:"store"`
	Include         []string          `json:"include"`
	MaxOutputTokens int               `json:"max_output_tokens,omitempty"`
	PromptCacheKey  string            `json:"prompt_cache_key,omitempty"`
	ClientMetadata  map[string]string `json:"client_metadata,omitempty"`
	Reasoning       *reasoning        `json:"reasoning,omitempty"`
}

type reasoning struct {
	Effort  string `json:"effort"`
	Summary string `json:"summary,omitempty"`
}

type content struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	ImageURL string `json:"image_url,omitempty"`
}

type inputItem struct {
	Raw         json.RawMessage `json:"-"`
	Type        string          `json:"type"`
	Role        string          `json:"role,omitempty"`
	Content     []content       `json:"content,omitempty"`
	CallID      string          `json:"call_id,omitempty"`
	Name        string          `json:"name,omitempty"`
	Arguments   string          `json:"arguments,omitempty"`
	Output      *string         `json:"output,omitempty"`
	OutputItems []content       `json:"-"`
}

type tool struct {
	Type        string          `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
	Strict      bool            `json:"strict"`
}

const webSearch = "web_search"

func (t tool) MarshalJSON() ([]byte, error) {
	if t.Type == webSearch || t.Type == imageGeneration {
		return json.Marshal(struct {
			Type string `json:"type"`
		}{t.Type})
	}
	type wireTool tool
	return json.Marshal(wireTool(t))
}

func makeRequest(input provider.Input) (request, string, error) {
	if err := input.Reasoning.Validate(provider.OpenAI, input.MaxTokens); err != nil {
		return request{}, "", err
	}
	if strings.TrimSpace(input.Model) == "" || input.MaxTokens < 0 || len(input.Messages) == 0 || !input.Cache.Valid() || len(input.CacheKey) > 64 {
		return request{}, "", provider.ErrInvalidInput
	}
	if !headerValue(input.Credential.AccessToken) {
		return request{}, "", provider.ErrCredentials
	}
	wire := request{Model: input.Model, Instructions: input.System, Stream: true, Input: []inputItem{},
		Include: []string{"reasoning.encrypted_content"}}
	if input.Reasoning.Effort != "" {
		wire.Reasoning = &reasoning{Effort: input.Reasoning.Effort}
	}
	if input.Cache != provider.CacheProviderDefault {
		wire.PromptCacheKey = input.CacheKey
	}
	var endpoint string
	switch input.Credential.Mode {
	case provider.APIKey:
		endpoint = apiEndpoint
		wire.MaxOutputTokens = input.MaxTokens
	case provider.OAuth:
		if !headerValue(input.Credential.AccountID) {
			return request{}, "", provider.ErrCredentials
		}
		if wire.PromptCacheKey != "" && !headerValue(wire.PromptCacheKey) {
			return request{}, "", provider.ErrInvalidInput
		}
		endpoint = codexEndpoint
		if wire.Reasoning != nil {
			wire.Reasoning.Summary = "auto"
		}
	default:
		return request{}, "", provider.ErrInvalidInput
	}
	for _, message := range input.AnsweredResults(provider.HostedAsText(input.Messages, provider.OpenAI)) {
		if message.Role != provider.User && len(message.Images) > 0 || message.Role != provider.ToolRole && len(message.ResultImages) > 0 {
			return request{}, "", provider.ErrInvalidInput
		}
		if message.Role == provider.Assistant && message.Native != nil && message.Native.Provider == provider.OpenAI {
			for _, block := range message.Native.Blocks {
				if !jsonObject(block) {
					return request{}, "", provider.ErrInvalidInput
				}
				block, err := replayed(block)
				if err != nil {
					return request{}, "", err
				}
				wire.Input = append(wire.Input, inputItem{Raw: block})
			}
			continue
		}
		switch message.Role {
		case provider.User, provider.Assistant:
			if message.Role == provider.Assistant && message.Native == nil && message.Content == "" && len(message.ToolCalls) == 0 {
				continue
			}
			if message.Role == provider.User && len(message.ToolCalls) != 0 {
				return request{}, "", provider.ErrInvalidInput
			}
			if message.Content != "" || len(message.Images) > 0 || len(message.ToolCalls) == 0 {
				kind := "input_text"
				if message.Role == provider.Assistant {
					kind = "output_text"
				}
				item := inputItem{Type: "message", Role: string(message.Role)}
				if message.Content != "" {
					item.Content = append(item.Content, content{Type: kind, Text: message.Content})
				}
				for _, ref := range message.Images {
					encoded, err := input.ImageBase64(ref)
					if err != nil {
						return request{}, "", err
					}
					item.Content = append(item.Content, content{Type: "input_image", ImageURL: "data:" + ref.MediaType + ";base64," + encoded})
				}
				if len(item.Content) == 0 {
					return request{}, "", provider.ErrInvalidInput
				}
				wire.Input = append(wire.Input, item)
			}
			for _, call := range message.ToolCalls {
				if call.ID == "" || call.Name == "" || !jsonObject(call.Arguments) {
					return request{}, "", provider.ErrInvalidInput
				}
				wire.Input = append(wire.Input, inputItem{
					Type: "function_call", CallID: call.ID, Name: call.Name,
					Arguments: string(call.Arguments),
				})
			}
		case provider.ToolRole:
			if message.ToolCallID == "" || len(message.ToolCalls) != 0 {
				return request{}, "", provider.ErrInvalidInput
			}
			attached, note, err := input.ResultImages(message)
			if err != nil {
				return request{}, "", err
			}
			output := message.Content + note
			item := inputItem{Type: "function_call_output", CallID: message.ToolCallID, Output: &output}
			if len(attached) > 0 {
				item.Output = nil
				if output != "" {
					item.OutputItems = append(item.OutputItems, content{Type: "input_text", Text: output})
				}
				for _, ref := range attached {
					encoded, err := input.ImageBase64(ref)
					if err != nil {
						return request{}, "", err
					}
					item.OutputItems = append(item.OutputItems, content{Type: "input_image", ImageURL: "data:" + ref.MediaType + ";base64," + encoded})
				}
			}
			wire.Input = append(wire.Input, item)
		default:
			return request{}, "", provider.ErrInvalidInput
		}
	}
	for _, definition := range input.Tools {
		if definition.Name == "" || !jsonObject(definition.Parameters) {
			return request{}, "", provider.ErrInvalidInput
		}
		wire.Tools = append(wire.Tools, tool{
			Type: "function", Name: definition.Name, Description: definition.Description,
			Parameters: definition.Parameters,
		})
	}
	if input.WorkWire().Offered {
		def := provider.WorkTool()
		wire.Tools = append(wire.Tools, tool{Type: "function", Name: def.Name, Description: def.Description, Parameters: def.Parameters})
	}
	if input.WebSearch != nil && input.Credential.Mode == provider.OAuth {
		wire.Tools = append(wire.Tools, tool{Type: webSearch})
	}
	if input.ImageGeneration && input.Credential.Mode == provider.OAuth {
		wire.Tools = append(wire.Tools, tool{Type: imageGeneration})
	}
	return wire, endpoint, nil
}

func replayed(block json.RawMessage) (json.RawMessage, error) {
	var item map[string]json.RawMessage
	if err := json.Unmarshal(block, &item); err != nil {
		return nil, provider.ErrInvalidInput
	}
	if string(item["type"]) != `"web_search_call"` {
		return block, nil
	}
	delete(item, "id")
	data, err := json.Marshal(item)
	if err != nil {
		return nil, provider.ErrInvalidInput
	}
	return data, nil
}

func (item inputItem) MarshalJSON() ([]byte, error) {
	if item.Raw != nil {
		return item.Raw, nil
	}
	type wireItem inputItem
	if item.OutputItems != nil {
		return json.Marshal(struct {
			wireItem
			Output []content `json:"output"`
		}{wireItem(item), item.OutputItems})
	}
	return json.Marshal(wireItem(item))
}

func jsonObject(raw []byte) bool {
	trimmed := strings.TrimSpace(string(raw))
	return strings.HasPrefix(trimmed, "{") && json.Valid(raw)
}

func headerValue(value string) bool {
	if value == "" || strings.TrimSpace(value) != value {
		return false
	}
	for _, ch := range value {
		if ch < 33 || ch > 126 {
			return false
		}
	}
	return true
}
