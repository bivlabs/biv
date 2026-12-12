package openai

import (
	"encoding/json"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestHoldsPicturesOnlyForCompactionOverAWithheldPicture(t *testing.T) {
	native := func(kind string) provider.Message {
		return provider.Message{Role: provider.Assistant, Native: &provider.NativeState{Provider: provider.OpenAI,
			Blocks: []json.RawMessage{json.RawMessage(`{"type":"` + kind + `","encrypted_content":"opaque"}`)}}}
	}
	withheld := provider.Message{Role: provider.User, Content: "see", PicturesWithheld: 2}
	plain := provider.Message{Role: provider.User, Content: "next"}
	for _, tc := range []struct {
		name     string
		messages []provider.Message
		want     bool
	}{
		{"compacted over a picture", []provider.Message{withheld, native("compaction"), plain}, true},
		{"picture after the compaction", []provider.Message{plain, native("compaction"), withheld}, false},
		{"no picture", []provider.Message{plain, native("compaction"), plain}, false},
		{"reasoning only", []provider.Message{withheld, native("reasoning"), plain}, false},
		{"no compaction", []provider.Message{withheld, plain}, false},
	} {
		if got := (&Client{}).HoldsPictures(provider.Input{Messages: tc.messages}); got != tc.want {
			t.Errorf("%s: %t", tc.name, got)
		}
	}
}
