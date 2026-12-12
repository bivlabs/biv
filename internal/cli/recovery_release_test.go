package cli_test

import (
	"errors"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

func TestHoldsAndReleaseUseTheEngineRoutes(t *testing.T) {
	var (
		mu       sync.Mutex
		requests []string
		body     string
		receipt  = `{"release":{"request_id":"rel-1","kind":"run","id":"R1","workspace":"/work","preserved":"recovery/preserved/runs/R1.jsonl"},"held":false}`
		listed   = `{"held":true,"service_wide":false,"holds":[{"kind":"run","id":"R1","code":"invalid_json","sequence":7,"workspace":"/work","request_id":"q1","session_id":"S1","owner_run_id":"","releasable":true,"blocked_by":[]}]}`
	)
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		requests = append(requests, r.Method+" "+r.URL.RequestURI())
		switch r.URL.Path {
		case "/v1/workspaces/holds":
			sendJSON(t, w, listed)
		case "/v1/recovery/releases":
			data, _ := io.ReadAll(r.Body)
			body = string(data)
			sendJSON(t, w, receipt)
		}
	})
	c := client.New(h.socket)
	holds, err := c.WorkspaceHolds(bounded(t), "/work")
	want := protocol.WorkspaceHolds{Held: true, Holds: []protocol.Hold{{Kind: "run", ID: "R1", Workspace: "/work", SessionID: "S1",
		Releasable: true, BlockedBy: []protocol.HoldBlocker{}}}}
	if err != nil || !reflect.DeepEqual(holds, want) {
		t.Fatalf("holds %+v: %v", holds, err)
	}
	release := protocol.HoldRelease{RequestID: "rel-1", Workspace: "/work", Kind: "run", ID: "R1", OwnerInput: &protocol.OwnerInput{}}
	got, err := c.ReleaseHold(bounded(t), release)
	if err != nil || got.Held || got.Release.ID != "R1" {
		t.Fatalf("receipt %+v: %v", got, err)
	}
	mu.Lock()
	if !slices.Equal(requests, []string{"GET /v1/workspaces/holds?workspace=%2Fwork", "POST /v1/recovery/releases"}) ||
		body != `{"request_id":"rel-1","workspace":"/work","kind":"run","id":"R1","owner_input":{}}` {
		t.Fatalf("requests %q body %s", requests, body)
	}
	receipt = strings.Replace(receipt, `"id":"R1"`, `"id":"R2"`, 1)
	listed = strings.Replace(listed, `"kind":"run"`, `"kind":"file"`, 1)
	mu.Unlock()
	if _, err := c.WorkspaceHolds(bounded(t), "/work"); !errors.Is(err, protocol.ErrProtocol) {
		t.Fatalf("a hold of an unknown kind: %v", err)
	}
	if _, err := c.ReleaseHold(bounded(t), release); !errors.Is(err, protocol.ErrProtocol) {
		t.Fatalf("a receipt for another record: %v", err)
	}
	release.OwnerInput = nil
	if _, err := c.ReleaseHold(bounded(t), release); !errors.Is(err, protocol.ErrInvalid) {
		t.Fatalf("a release without owner input: %v", err)
	}
}
