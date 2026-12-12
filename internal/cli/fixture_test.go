package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/cli"
)

type harness struct {
	socket string
}

func newHarness(t *testing.T, handler http.HandlerFunc) harness {
	t.Helper()
	return newHarnessAnswering(t, nil, handler)
}

func newHarnessAnswering(t *testing.T, own []string, handler http.HandlerFunc) harness {
	t.Helper()
	return newFeatureHarness(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || slices.Contains(own, r.URL.Path) {
			handler(w, r)
			return
		}
		switch r.URL.Path {
		case "/v1/capabilities":
			sendJSON(t, w, `{"product":"biv-core","version":1,"features":[]}`)
		case "/v1/models/slots":
			sendJSON(t, w, `{"slots":[]}`)
		case "/v1/skills":
			sendJSON(t, w, `[]`)
		default:
			handler(w, r)
		}
	})
}

func admitWork(t *testing.T, handler http.HandlerFunc, w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost || r.URL.Path != "/v1/runs" {
		return false
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		t.Error(err)
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	var sent struct {
		Disposition json.RawMessage `json:"work_disposition"`
	}
	if json.Unmarshal(body, &sent) != nil || len(sent.Disposition) == 0 {
		handler(w, r)
		return true
	}
	recorded := httptest.NewRecorder()
	handler(recorded, r)
	reply := recorded.Body.Bytes()
	var receipt struct {
		Request json.RawMessage `json:"request"`
	}
	status := recorded.Code
	admitted := status == http.StatusOK || status == http.StatusAccepted
	if admitted && json.Unmarshal(reply, &receipt) == nil && bytes.HasPrefix(bytes.TrimSpace(reply), []byte("{")) {
		switch {
		case bytes.Contains(receipt.Request, []byte(`"work_disposition"`)):
		case len(receipt.Request) == 0:
			trimmed := bytes.TrimSpace(reply)
			reply = append([]byte(`{"request":`+string(body)+`,`), trimmed[1:]...)
		default:
			reply = bytes.Replace(reply, receipt.Request, body, 1)
		}
		status = http.StatusAccepted
	}
	for key, values := range recorded.Header() {
		w.Header()[key] = values
	}
	w.WriteHeader(status)
	if _, err := w.Write(reply); err != nil {
		t.Error(err)
	}
	return true
}

func newFeatureHarness(t *testing.T, handler http.HandlerFunc) harness {
	t.Helper()
	directory, err := os.MkdirTemp("", "biv-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(directory); err != nil {
			t.Error(err)
		}
	})
	socket := filepath.Join(directory, "core.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	drained := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !admitWork(t, handler, w, r) {
			handler(w, r)
		}
		_, _ = io.Copy(io.Discard, r.Body)
	})
	server := &http.Server{Handler: drained, ReadHeaderTimeout: 5 * time.Second}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Error(err)
		}
		select {
		case err := <-done:
			if !errors.Is(err, http.ErrServerClosed) {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("fixture server did not stop")
		}
	})
	return harness{socket: socket}
}

func (h harness) run(ctx context.Context, args ...string) ([]byte, error) {
	var output bytes.Buffer
	err := cli.Run(ctx, append([]string{"--core-socket", h.socket}, args...), cli.Streams{
		In: bytes.NewBufferString("stdin task"), Out: &output, Err: io.Discard,
	})
	return output.Bytes(), err
}

func bounded(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func sendJSON(t *testing.T, w http.ResponseWriter, data string) {
	t.Helper()
	if _, err := io.WriteString(w, data); err != nil {
		t.Error(err)
	}
}

func equalJSON(t *testing.T, actual []byte, expected string) {
	t.Helper()
	var got, want bytes.Buffer
	if err := json.Compact(&got, actual); err != nil {
		t.Fatalf("invalid actual JSON: %v: %s", err, actual)
	}
	if err := json.Compact(&want, []byte(expected)); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Bytes(), want.Bytes()) {
		t.Errorf("JSON payload changed:\ngot  %s\nwant %s", got.Bytes(), want.Bytes())
	}
}
