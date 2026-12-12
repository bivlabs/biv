package client

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestComparisonContextKeepsDiffAndOriginalReferencesWithoutSnapshotBodies(t *testing.T) {
	f := newGoalFixture(t, true)
	decision := f.reviewed()
	var request protocol.Request
	if err := json.Unmarshal(decision.Payload, &request); err != nil {
		t.Fatal(err)
	}
	ref := request.ReviewReference
	original := f.events[ref.RunID][ref.Sequence-1]
	review := original["review"].(map[string]any)
	const body = "package example\n\nconst Answer = 42\n"
	const diff = "--- /dev/null\n+++ answer.go\n+package example\n+const Answer = 42\n"
	review["target"].(map[string]any)["entries"] = []any{
		map[string]any{"path": "answer.go", "kind": "file", "size": len(body), "content": []byte(body)},
	}
	review["diff"] = map[string]any{
		"changes":    []any{map[string]any{"path": "answer.go", "diff": diff}},
		"incomplete": false, "truncated": true,
	}
	review["future_counter"] = json.RawMessage("9007199254740993")
	before := goalRaw(original)

	prepared, err := f.client.PrepareIntentComparison(t.Context(), request,
		protocol.IntentEvidenceRef{RunID: ref.RunID, Sequence: ref.Sequence})
	if err != nil {
		t.Fatal(err)
	}
	var packet struct {
		Review struct {
			Sequence uint64 `json:"sequence"`
			SHA256   string `json:"source_event_sha256"`
			Review   struct {
				Target struct {
					Entries []map[string]json.RawMessage `json:"entries"`
				} `json:"target"`
				Diff struct {
					Changes []struct {
						Diff string `json:"diff"`
					} `json:"changes"`
					Truncated bool `json:"truncated"`
				} `json:"diff"`
				Future json.RawMessage `json:"future_counter"`
			} `json:"review"`
		} `json:"review"`
	}
	_, data, _ := strings.Cut(prepared.Prompt, "\n")
	if err := json.Unmarshal([]byte(data), &packet); err != nil {
		t.Fatal(err)
	}
	view := packet.Review
	if len(view.Review.Target.Entries) != 1 || len(view.Review.Target.Entries[0]["content"]) != 0 {
		t.Fatal("model context retained a duplicate stored file body")
	}
	var source struct {
		Sequence uint64 `json:"sequence"`
		Field    string `json:"field"`
		Path     string `json:"path"`
	}
	if json.Unmarshal(view.Review.Target.Entries[0]["content_ref"], &source) != nil ||
		source.Sequence != ref.Sequence || source.Field != "review_file" || source.Path != "answer.go" {
		t.Fatalf("missing exact original file reference: %+v", source)
	}
	if view.Sequence != ref.Sequence || view.SHA256 != fmt.Sprintf("%x", sha256.Sum256(before)) ||
		len(view.Review.Diff.Changes) != 1 || view.Review.Diff.Changes[0].Diff != diff ||
		!view.Review.Diff.Truncated || string(view.Review.Future) != "9007199254740993" ||
		string(goalRaw(original)) != string(before) {
		t.Fatal("projection changed original evidence, diff, truncation or extension data")
	}
}
