package openai

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"

	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/provider"
)

func compactedMessages(input provider.Input, blocks []json.RawMessage) ([]provider.Message, error) {
	var result []provider.Message
	for _, raw := range blocks {
		var item struct {
			Type    string    `json:"type"`
			Role    string    `json:"role"`
			Content []content `json:"content"`
		}
		if json.Unmarshal(raw, &item) != nil || item.Type == imageGenerationCall {
			return nil, provider.ErrCompaction
		}
		containsImage := false
		for _, part := range item.Content {
			containsImage = containsImage || part.Type == "input_image"
		}
		if item.Type != "message" || !containsImage {
			if len(result) == 0 || result[len(result)-1].Native == nil {
				result = append(result, provider.Message{Role: provider.Assistant,
					Native: &provider.NativeState{Provider: provider.OpenAI}})
			}
			native := result[len(result)-1].Native
			native.Blocks = append(native.Blocks, raw)
			continue
		}
		if item.Role != "user" {
			return nil, provider.ErrCompaction
		}
		message := provider.Message{Role: provider.User}
		for i, part := range item.Content {
			switch part.Type {
			case "input_text":
				if i != 0 {
					return nil, provider.ErrCompaction
				}
				message.Content = part.Text
			case "input_image":
				ref, err := retainedImage(input, part.ImageURL)
				if err != nil {
					return nil, err
				}
				message.Images = append(message.Images, ref)
			default:
				return nil, provider.ErrCompaction
			}
		}
		for _, original := range input.Messages {
			if original.Role != provider.ToolRole || len(original.ResultImages) == 0 {
				continue
			}
			normalized := input.AnsweredResults([]provider.Message{original})[0]
			if normalized.Content == message.Content && slices.Equal(normalized.Images, message.Images) {
				message = original
				break
			}
		}
		result = append(result, message)
	}
	return result, nil
}

func retainedImage(input provider.Input, source string) (images.Ref, error) {
	media, encoded, ok := strings.Cut(source, ";base64,")
	if !ok || len(encoded) > (images.MaxBytes+2)/3*4 {
		return images.Ref{}, provider.ErrCompaction
	}
	data, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil {
		return images.Ref{}, provider.ErrCompaction
	}
	ref, err := images.Inspect(data)
	if err != nil || media != "data:"+ref.MediaType || !bytes.Equal(data, input.ImageData[ref.ID]) {
		return images.Ref{}, provider.ErrCompaction
	}
	for _, message := range input.Messages {
		for _, candidates := range [][]images.Ref{message.Images, message.ResultImages} {
			for _, original := range candidates {
				ref.Name = original.Name
				if ref == original {
					return original, nil
				}
			}
		}
	}
	return images.Ref{}, provider.ErrCompaction
}
