package claudecode

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func picturesSession(block string) provider.Message {
	return provider.Message{Role: provider.Assistant, Content: "seen",
		Native: &provider.NativeState{Provider: provider.Anthropic, Blocks: []json.RawMessage{json.RawMessage(block)}}}
}

func TestKeptSessionStartsOverWhenItMayHoldAWithheldPicture(t *testing.T) {
	const old, clean = `{"type":"claude_code_session","session_id":"s1"}`, `{"type":"claude_code_session","session_id":"s1","no_pictures":true}`
	look := provider.Message{Role: provider.User, Content: "look at the chart"}
	withheld := look
	withheld.PicturesWithheld = 1
	next := provider.Message{Role: provider.User, Content: "what changed?"}
	for _, tc := range []struct {
		name     string
		messages []provider.Message
		resume   string
		unseen   int
	}{
		{"no withheld picture", []provider.Message{look, picturesSession(old), next}, "s1", 1},
		{"withheld picture it saw", []provider.Message{withheld, picturesSession(old), next}, "", 3},
		{"session without pictures", []provider.Message{withheld, picturesSession(clean), next}, "s1", 1},
		{"withheld picture it did not see", []provider.Message{look, picturesSession(old), withheld, next}, "s1", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session, text, _ := conversation(tc.messages)
			unseen := (&Client{}).Unseen(tc.messages)
			if session.SessionID != tc.resume || len(unseen) != tc.unseen {
				t.Fatalf("resumed %q with %d unseen messages", session.SessionID, len(unseen))
			}
			if tc.resume == "" && !strings.Contains(text, "look at the chart") {
				t.Fatalf("a fresh session lost the earlier messages: %q", text)
			}
		})
	}
}

func TestSessionBlockSaysNoPicturesOnlyWhenNoneWasSent(t *testing.T) {
	for _, tc := range []struct {
		withheld, pictures bool
		want               string
	}{
		{false, false, `{"type":"claude_code_session","session_id":"s"}`},
		{false, true, `{"type":"claude_code_session","session_id":"s"}`},
		{true, true, `{"type":"claude_code_session","session_id":"s"}`},
		{true, false, `{"type":"claude_code_session","session_id":"s","no_pictures":true}`},
	} {
		r := &run{session: "s", withheld: tc.withheld, pictures: tc.pictures}
		turn := r.turn(nil)
		if turn.Native == nil || len(turn.Native.Blocks) != 1 || string(turn.Native.Blocks[0]) != tc.want {
			t.Fatalf("withheld=%t pictures=%t: %+v", tc.withheld, tc.pictures, turn.Native)
		}
	}
}

func TestHoldsPicturesOnlyForAnOpenRunThatSentOne(t *testing.T) {
	c := &Client{runs: map[string]*run{"sent": {pictures: true}, "clean": {}}}
	for id, want := range map[string]bool{"sent": true, "clean": false, "ended": false} {
		if got := c.HoldsPictures(provider.Input{RunID: id}); got != want {
			t.Errorf("run %s holds pictures: %t", id, got)
		}
	}
}
