package claudecode_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

type picturesSessionBlock struct {
	SessionID  string `json:"session_id"`
	NoPictures bool   `json:"no_pictures"`
}

func picturesBlock(t *testing.T, turn provider.Turn) picturesSessionBlock {
	t.Helper()
	var state picturesSessionBlock
	if turn.Native == nil || len(turn.Native.Blocks) != 1 || json.Unmarshal(turn.Native.Blocks[0], &state) != nil || state.SessionID == "" {
		t.Fatalf("no session block on %+v", turn.Native)
	}
	return state
}

func TestASessionThatSawAWithheldPictureStartsOver(t *testing.T) {
	c, _, seen := client(t, "plain")
	old := &provider.NativeState{Provider: provider.Anthropic,
		Blocks: []json.RawMessage{json.RawMessage(`{"type":"claude_code_session","session_id":"session-7"}`)}}
	messages := []provider.Message{{Role: provider.User, Content: "look at the chart", PicturesWithheld: 1},
		{Role: provider.Assistant, Content: "seen", Native: old}, {Role: provider.User, Content: "what changed?"}}
	turn, err := c.Complete(t.Context(), provider.Input{RunID: "fresh", Model: "sonnet", Messages: messages}, nil)
	if err != nil {
		t.Fatal(err)
	}
	fake := seen()
	state := picturesBlock(t, turn)
	if strings.Contains(strings.Join(fake.Args, " "), "--resume") || !strings.Contains(fake.Prompt, "look at the chart") || !state.NoPictures {
		t.Fatalf("started with %v and %q, wrote %+v", fake.Args, fake.Prompt, state)
	}
	messages = append(messages, provider.Message{Role: provider.Assistant, Content: turn.Text, Native: turn.Native},
		provider.Message{Role: provider.User, Content: "and now?"})
	if _, err := c.Complete(t.Context(), provider.Input{RunID: "again", Model: "sonnet", Messages: messages}, nil); err != nil {
		t.Fatal(err)
	}
	if args := strings.Join(seen().Args, " "); !strings.Contains(args, "--resume "+state.SessionID) {
		t.Fatalf("the clean session was not resumed: %s", args)
	}
}

func TestAPictureSentInTheRunIsNeverCalledAbsent(t *testing.T) {
	earlier := provider.Message{Role: provider.User, Content: "earlier", PicturesWithheld: 1}
	tools := []provider.Tool{{Name: "echo", Description: "Returns its text.", Parameters: json.RawMessage(`{"type":"object"}`)},
		{Name: "browser_screenshot", Description: "Captures the page.", Parameters: json.RawMessage(`{"type":"object"}`)}}
	for _, way := range []string{"request", "tool result", "input"} {
		t.Run(way, func(t *testing.T) {
			mode := map[string]string{"request": "tool", "tool result": "tool-image", "input": "tool-steer"}[way]
			c, _, _ := client(t, mode)
			t.Setenv("PP_FAKE_STEERS", "1")
			refs, data := pictures(t, 1)
			request := provider.Message{Role: provider.User, Content: "hi"}
			if way == "request" {
				request.Images = refs
			}
			input := provider.Input{RunID: "run", Model: "sonnet", ImageData: data, Tools: tools, Messages: []provider.Message{earlier, request}}
			first, err := c.Complete(t.Context(), input, nil)
			if err != nil || len(first.ToolCalls) != 1 {
				t.Fatalf("the first step was %+v: %v", first, err)
			}
			if c.HoldsPictures(input) != (way == "request") {
				t.Fatalf("after its request the run holds pictures: %t", c.HoldsPictures(input))
			}
			result := provider.Message{Role: provider.ToolRole, ToolCallID: "toolu_1", Content: "pong"}
			if way == "tool result" {
				result.ResultImages = refs
			}
			input.Messages = append(input.Messages, provider.Message{Role: provider.Assistant, ToolCalls: first.ToolCalls, Native: first.Native}, result)
			if way == "input" {
				input.Messages = append(input.Messages, provider.Message{Role: provider.User, Content: "Also this.", Images: refs})
			}
			second, err := c.Complete(t.Context(), input, nil)
			if err != nil {
				t.Fatal(err)
			}
			if state := picturesBlock(t, second); state.NoPictures {
				t.Fatalf("a run that sent a picture wrote %+v", state)
			}
		})
	}
}
