package cli_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

func TestSessionLabelClientBindsMutationAndPreservesOriginalJSON(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprint(changed), func(t *testing.T) {
			input := protocol.SessionLabelChange{Workspace: t.TempDir(), SessionID: "S1", RequestID: "rename", Label: "plan"}
			var original string
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/sessions/labels" || r.Method != http.MethodPost {
					t.Errorf("unexpected label endpoint: %s %s", r.Method, r.URL)
				}
				var got protocol.SessionLabelChange
				if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
					t.Error(err)
					return
				}
				if got != input {
					t.Error("label submission changed")
				}
				if changed {
					got.SessionID = "another-session"
				}
				data, _ := json.Marshal(got)
				original = fmt.Sprintf(`{"run_id":"R1","sequence":5,"kind":"session_label_changed","session_label":%s,"future":9007199254740993}`, data)
				sendJSON(t, w, original)
			})
			event, err := client.New(h.socket).ChangeSessionLabel(bounded(t), input)
			if changed {
				if !errors.Is(err, protocol.ErrProtocol) {
					t.Fatalf("different label target accepted: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			data, err := json.Marshal(event)
			if err != nil {
				t.Fatal(err)
			}
			equalJSON(t, data, original)
			out, err := h.run(bounded(t), "sessions", "label", "--workspace", input.Workspace,
				"--session", input.SessionID, "--request-id", input.RequestID, "--text", input.Label)
			if err != nil {
				t.Fatal(err)
			}
			equalJSON(t, out, original)
		})
	}
}
