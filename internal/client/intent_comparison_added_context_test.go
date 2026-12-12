package client

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestComparisonAddedDiffDefersOnlyReadableCompleteOriginals(t *testing.T) {
	for _, tc := range []struct {
		name       string
		kind       string
		content    []byte
		truncated  bool
		incomplete bool
		binary     bool
		missing    bool
		deferFile  bool
	}{
		{name: "complete-added", kind: "added", content: []byte("package example\nconst Answer = 42\n"), deferFile: true},
		{name: "modified", kind: "modified", content: []byte("changed\n")},
		{name: "truncated", kind: "added", content: []byte("complete original\n"), truncated: true},
		{name: "incomplete", kind: "added", content: []byte("complete original\n"), incomplete: true},
		{name: "binary", kind: "added", content: []byte{0xff, 0}, binary: true},
		{name: "missing-original", kind: "added", content: []byte("not retained\n"), missing: true},
		{name: "escaped-source-over-limit", kind: "added", content: []byte(strings.Repeat(`"`, 70<<10) + "\n")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGoalFixture(t, true)
			decision := f.reviewed()
			var request protocol.Request
			if err := json.Unmarshal(decision.Payload, &request); err != nil {
				t.Fatal(err)
			}
			ref := request.ReviewReference
			original := f.events[ref.RunID][ref.Sequence-1]
			review := original["review"].(map[string]any)
			entry := map[string]any{
				"path": "answer.go", "kind": "file", "size": len(tc.content),
				"sha256": fmt.Sprintf("%x", sha256.Sum256(tc.content)),
			}
			if !tc.missing {
				entry["content"] = tc.content
			}
			review["target"].(map[string]any)["entries"] = []any{entry}
			diff := "--- /dev/null\n+++ answer.go\n+" + strings.ReplaceAll(string(tc.content), "\n", "\n+")
			if tc.binary {
				diff = "Binary files /dev/null and answer.go differ\n"
			}
			change := map[string]any{
				"path": "answer.go", "kind": tc.kind, "diff": diff,
				"binary": tc.binary, "incomplete": tc.incomplete, "truncated": tc.truncated,
				"future_counter": json.RawMessage("9007199254740993"),
			}
			review["diff"] = map[string]any{
				"changes": []any{change}, "incomplete": tc.incomplete, "truncated": tc.truncated,
			}
			before := goalRaw(original)

			prepared, err := f.client.PrepareIntentComparison(t.Context(), request,
				protocol.IntentEvidenceRef{RunID: ref.RunID, Sequence: ref.Sequence})
			if err != nil {
				t.Fatal(err)
			}
			var packet struct {
				Review struct {
					SHA256 string `json:"source_event_sha256"`
					Review struct {
						Diff struct {
							Changes []struct {
								Diff       *string         `json:"diff"`
								Kind       string          `json:"kind"`
								Truncated  bool            `json:"truncated"`
								Incomplete bool            `json:"incomplete"`
								Binary     bool            `json:"binary"`
								Future     json.RawMessage `json:"future_counter"`
								Source     *struct {
									RunID    string `json:"run_id"`
									Sequence uint64 `json:"sequence"`
									Field    string `json:"field"`
									Path     string `json:"path"`
								} `json:"content_ref"`
							} `json:"changes"`
						} `json:"diff"`
					} `json:"review"`
				} `json:"review"`
			}
			_, data, _ := strings.Cut(prepared.Prompt, "\n")
			if err := json.Unmarshal([]byte(data), &packet); err != nil {
				t.Fatal(err)
			}
			if len(packet.Review.Review.Diff.Changes) != 1 {
				t.Fatal("projection changed the change inventory")
			}
			got := packet.Review.Review.Diff.Changes[0]
			if tc.deferFile {
				if got.Diff != nil || got.Source == nil || got.Source.RunID != ref.RunID ||
					got.Source.Sequence != ref.Sequence || got.Source.Field != "review_file" || got.Source.Path != "answer.go" {
					t.Fatal("complete added file was not represented by one exact source reference")
				}
			} else if got.Diff == nil || *got.Diff != diff || got.Source != nil {
				t.Fatal("projection discarded a diff without a complete bounded source replacement")
			}
			if got.Kind != tc.kind || got.Truncated != tc.truncated || got.Incomplete != tc.incomplete ||
				got.Binary != tc.binary || string(got.Future) != "9007199254740993" ||
				packet.Review.SHA256 != fmt.Sprintf("%x", sha256.Sum256(before)) ||
				string(goalRaw(original)) != string(before) || prepared.SessionID != "" || prepared.Fork != nil ||
				prepared.AllowWrite || prepared.AllowExec {
				t.Fatal("projection changed evidence, independent session or read-only authority")
			}
		})
	}
}
