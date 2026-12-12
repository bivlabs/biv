package cli_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

func TestComparisonPinsLiveRunsWithoutFollowingOrCancelling(t *testing.T) {
	detached := make(chan string, 2)
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(r.URL.Path, "/")
		if r.Method != "GET" || len(parts) < 4 {
			t.Errorf("comparison performed a non-read operation: %s %s", r.Method, r.URL)
			w.WriteHeader(400)
			return
		}
		id := parts[3]
		state := "running"
		if id == "R" {
			state = "failed"
		}
		if len(parts) == 4 {
			sendJSON(t, w, fmt.Sprintf(`{"id":%q,"session_id":%q,"state":%q,"sequence":4,"request":{"workspace":"/work","fork":{"run_id":"BASE","sequence":9}},"future":9007199254740993}`, id, id, state))
			return
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		data := fmt.Sprintf(`{"run_id":%q,"sequence":1,"kind":"state"}
{"run_id":%q,"sequence":2,"kind":"message","message":{"role":"assistant","content":"%s observed answer","native":{"value":9007199254740995}},"future":9007199254740997}
{"run_id":%q,"sequence":3,"kind":"usage","usage":{"native":{"value":9007199254740999}}}
{"run_id":%q,"sequence":4,"kind":"state"}
{"run_id":%q,"sequence":5,"kind":"message","message":{"role":"assistant","content":"future answer must not leak"}}
`, id, id, id, id, id, id)
		if _, err := fmt.Fprint(w, data); err != nil {
			t.Error(err)
			return
		}
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-r.Context().Done()
		detached <- id
	})
	output, err := h.run(bounded(t), "compare", "L", "R")
	if err != nil {
		t.Fatal(err)
	}
	var comparison protocol.Comparison
	if err := json.Unmarshal(output, &comparison); err != nil {
		t.Fatal(err)
	}
	if comparison.Left.Through != 4 || comparison.Right.Through != 4 ||
		comparison.Left.Run.State != protocol.Running || comparison.Right.Run.State != protocol.Failed ||
		comparison.Left.Message == nil || comparison.Left.Message.Sequence != 2 ||
		comparison.Right.Message == nil || comparison.Right.Message.Sequence != 2 ||
		len(comparison.Left.Usage) != 1 || len(comparison.Right.Usage) != 1 {
		t.Fatalf("comparison moved its cut or lost original state: %+v", comparison)
	}
	if strings.Contains(string(output), "future answer") || !strings.Contains(string(output), "9007199254740999") ||
		!strings.Contains(string(output), "9007199254740997") {
		t.Fatalf("future data leaked or original payload was lost: %s", output)
	}
	ctx := bounded(t)
	for range 2 {
		select {
		case <-detached:
		case <-ctx.Done():
			t.Fatal("comparison left a live event observer attached")
		}
	}
}

func TestComparisonRejectsIncompletePrefixesAndDifferentWorkspaces(t *testing.T) {
	for _, differentWorkspace := range []bool{false, true} {
		t.Run(fmt.Sprintf("different-workspace=%t", differentWorkspace), func(t *testing.T) {
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
				id := strings.Split(r.URL.Path, "/")[3]
				if strings.HasSuffix(r.URL.Path, "/events") {
					if differentWorkspace {
						t.Error("cross-workspace comparison started reading history")
					}
					_, err := fmt.Fprintf(w, "{\"run_id\":%q,\"sequence\":1,\"kind\":\"state\"}\n{\"run_id\":%q,\"sequence\":2,\"kind\":\"state\"}\n", id, id)
					if err != nil {
						t.Error(err)
					}
					return
				}
				workspace := "/work"
				if differentWorkspace && id == "R" {
					workspace = "/other"
				}
				sendJSON(t, w, fmt.Sprintf(`{"id":%q,"state":"completed","sequence":3,"request":{"workspace":%q}}`, id, workspace))
			})
			_, err := client.New(h.socket).Compare(bounded(t), "L", "R")
			want := protocol.ErrProtocol
			if differentWorkspace {
				want = protocol.ErrInvalid
			}
			if !errors.Is(err, want) {
				t.Fatalf("invalid comparison accepted: %v", err)
			}
		})
	}
}
