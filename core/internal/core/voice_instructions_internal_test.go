package core

import (
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/turnpolicy"
)

func TestVoiceInstructionsOnlyForLoopRequests(t *testing.T) {
	const marker = "\n\nVoice:\n"
	loop := requestPolicy("base", Request{Mode: "work", Instructions: turnpolicy.InteractiveInstructions, Loop: LoopRequest{Version: 1}})
	if strings.Count(loop, marker) != 1 {
		t.Fatalf("loop request carries %d Voice sections", strings.Count(loop, marker))
	}
	for _, tc := range []struct {
		request Request
		want    string
	}{
		{Request{Mode: "work"}, "base\n\nCurrent mode: work."},
		{Request{Mode: "plan", Instructions: "app"}, "base\n\nApplication instructions:\napp\n\nCurrent mode: plan."},
	} {
		if got := requestPolicy("base", tc.request); got != tc.want {
			t.Fatalf("non-loop request changed: %q", got)
		}
	}
}
