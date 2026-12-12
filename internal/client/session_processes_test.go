package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func sessionProcess(id, state, session string, keep bool) string {
	request := `{"request_id":"r_` + id + `","argv":["python3","-m","http.server"],"timeout_seconds":0`
	if keep {
		request += `,"keep":true`
	}
	return `{"id":"` + id + `","state":"` + state + `","owner":{"run_id":"run_` + id + `","session_id":"` + session +
		`","workspace":"/work"},"request":` + request + `},"exit_code":null,"dropped_bytes":0,"sequence":1,"future":{"x":1}}`
}

func TestStopSessionProcessesStopsOnlyTheSessionsRunningUnkeptProcesses(t *testing.T) {
	var mu sync.Mutex
	var cancels []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/processes":
			_, _ = io.WriteString(w, "["+strings.Join([]string{
				sessionProcess("P1", "running", "S1", false),
				sessionProcess("P2", "running", "S1", true),
				sessionProcess("P3", "completed", "S1", false),
				sessionProcess("P4", "running", "OTHER", false),
				sessionProcess("P5", "running", "S3", false),
				sessionProcess("P6", "running", "S3", false),
			}, ",")+"]")
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/processes/") && strings.HasSuffix(r.URL.Path, "/cancel"):
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/processes/"), "/cancel")
			mu.Lock()
			cancels = append(cancels, id)
			mu.Unlock()
			if id == "P5" {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"error":"signal refused","code":"internal"}`)
				return
			}
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, `{}`)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", strings.TrimPrefix(server.URL, "http://"))
	}}
	defer transport.CloseIdleConnections()
	c := &Client{http: &http.Client{Transport: transport}}

	got, err := c.StopSessionProcesses(t.Context(), []string{"S1", "S3"})
	ids := func(records []protocol.Process) (out []string) {
		for _, record := range records {
			out = append(out, record.ID)
		}
		return out
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(cancels, []string{"P1", "P5", "P6"}) {
		t.Fatalf("cancelled %v, want the sessions' running unkept processes P1 P5 P6, trying past the failure", cancels)
	}
	if !slices.Equal(ids(got.Stopped), []string{"P1", "P6"}) || !slices.Equal(ids(got.Kept), []string{"P2"}) {
		t.Fatalf("stopped %v kept %v, want [P1 P6] and [P2]", ids(got.Stopped), ids(got.Kept))
	}
	if raw, err := json.Marshal(got.Kept[0]); err != nil || !strings.Contains(string(raw), `"keep":true`) ||
		!strings.Contains(string(raw), `"future":{"x":1}`) || !got.Kept[0].Request.Keep {
		t.Fatalf("the kept record lost request.keep or an unknown field: %s %v", raw, err)
	}
	var refused *HTTPError
	if len(got.Failed) != 1 || got.Failed[0].Process.ID != "P5" || !errors.As(got.Failed[0].Err, &refused) {
		t.Fatalf("failed %+v, want P5 with the core's refusal", got.Failed)
	}
	if !errors.As(err, &refused) || !strings.Contains(err.Error(), "P5") {
		t.Fatalf("error %v does not report the failed process", err)
	}
}
