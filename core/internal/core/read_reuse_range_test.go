package core

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestRangeReadCannotBecomeWholeFileQuote(t *testing.T) {
	j, err := openJournal(filepath.Join(t.TempDir(), "fixture.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := j.file.Close(); err != nil {
			t.Error(err)
		}
	})
	e := Engine{runs: map[RunID]*activeRun{"origin": {journal: j}}}
	for _, tc := range []struct {
		id, args string
		whole    bool
	}{{"legacy", `{"path":"file"}`, true}, {"range", `{"path":"file","offset_bytes":0}`, false}} {
		call := provider.ToolCall{ID: tc.id, Name: "read_file", Arguments: json.RawMessage(tc.args)}
		if err := j.append(Event{Kind: "message", Message: &provider.Message{Role: provider.Assistant, ToolCalls: []provider.ToolCall{call}}}); err != nil {
			t.Fatal(err)
		}
		if err := j.append(Event{Kind: "message", Message: &provider.Message{Role: provider.ToolRole, ToolCallID: call.ID, Content: "same quote"}}); err != nil {
			t.Fatal(err)
		}
		_, _, ok := readFileSourceLocked(e.runs["origin"], memory.Source{RunID: "origin", Sequence: j.run.Sequence})
		if ok != tc.whole {
			t.Fatalf("%s whole-file attribution = %t", tc.id, ok)
		}
	}
}
