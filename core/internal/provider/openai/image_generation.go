package openai

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"

	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/provider"
)

const (
	imageGeneration     = "image_generation"
	imageGenerationCall = "image_generation_call"
	imageFrameLimit     = (images.MaxTotalBytes+2)/3*4 + (4 << 20)
)

func imageArguments(item outputItem) (json.RawMessage, error) {
	return json.Marshal(struct {
		Prompt string `json:"revised_prompt,omitempty"`
	}{item.RevisedPrompt})
}

func (s *responseStream) reportImage(state *outputState, item outputItem, done bool) error {
	if item.ID == "" || len(item.RevisedPrompt) > 64<<10 {
		return protocolFailure("image generation identity or prompt is invalid")
	}
	if !state.started {
		state.started = true
		if err := s.report(provider.Progress{Kind: provider.ProgressToolCall, CallID: item.ID, Name: imageGeneration}); err != nil {
			return err
		}
	}
	if !done || state.reported {
		return nil
	}
	if item.Status != "completed" && item.Status != "failed" {
		status := item.Status
		switch status {
		case "", "in_progress", "generating", "cancelled", "incomplete":
		default:
			status = fmt.Sprintf("unrecognized sha256:%x", sha256.Sum256([]byte(status)))
		}
		return incomplete(fmt.Sprintf("image generation finished with status %q (encoded result bytes: %d)", status, len(item.Result)))
	}
	state.reported = true
	args, err := imageArguments(item)
	if err != nil {
		return protocolFailure("image prompt cannot be encoded")
	}
	if err := s.report(provider.Progress{Kind: provider.ProgressToolCall, CallID: item.ID, Text: string(args)}); err != nil {
		return err
	}
	return s.report(provider.Progress{Kind: provider.ProgressToolCallDone, CallID: item.ID})
}

func generatedImage(item outputItem) (provider.HostedCall, error) {
	args, err := imageArguments(item)
	if err != nil {
		return provider.HostedCall{}, protocolFailure("image prompt cannot be encoded")
	}
	call := provider.HostedCall{Call: provider.ToolCall{ID: item.ID, Name: imageGeneration,
		Arguments: args, Hosted: true}, Failed: item.Status != "completed"}
	if call.Failed {
		call.Result = `{"status":"failed","error":"The provider did not complete image generation."}`
		return call, nil
	}
	if len(item.Result) == 0 || len(item.Result) > (images.MaxBytes+2)/3*4 {
		return provider.HostedCall{}, protocolFailure("generated image encoding exceeds the image limit or is empty")
	}
	data, err := base64.StdEncoding.Strict().DecodeString(item.Result)
	if err != nil {
		return provider.HostedCall{}, protocolFailure("generated image encoding is invalid")
	}
	if _, err := images.Inspect(data); err != nil {
		return provider.HostedCall{}, protocolFailure("generated image is invalid or exceeds the image limits")
	}
	call.Image = data
	call.Result = `{"status":"pending","detail":"Image bytes received; local persistence is not complete."}`
	return call, nil
}
