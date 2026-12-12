package server_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

func journalStreamFixture(t *testing.T) (*capabilityFixture, string, map[string][][]byte, map[string]string) {
	t.Helper()
	directory, workspace := t.TempDir(), canonicalTestWorkspace(t)
	run := core.Run{ID: "R1", SessionID: "S1", SessionIndex: 1, State: core.Completed,
		Request: scopedRequest(workspace, "replayed")}
	process := processes.Record{ID: "P1", State: processes.Completed,
		Owner:   processes.Owner{RunID: "R1", Workspace: workspace},
		Request: processes.Start{RequestID: "recorded", Argv: []string{"fixture-not-executed"}, Timeout: 10}}
	originals := make(map[string][][]byte)
	paths := make(map[string]string)
	for _, spec := range []struct {
		endpoint, folder, id, identity string
		first                          any
	}{
		{"/v1/runs/R1", "runs", "R1", "run_id", core.Event{Sequence: 1, RunID: "R1", Kind: "state", Run: &run}},
		{"/v1/processes/P1", "processes", "P1", "process_id", processes.Event{Sequence: 1, ProcessID: "P1", Kind: "state", Process: &process}},
	} {
		first, err := json.Marshal(spec.first)
		if err != nil {
			t.Fatal(err)
		}
		records := [][]byte{first}
		for sequence := 2; sequence <= 270; sequence++ {
			payload := "original"
			if sequence == 130 {
				payload = strings.Repeat("x", (1<<20)+64)
			}
			records = append(records, []byte(fmt.Sprintf(
				`{"sequence":%d,%q:%q,"kind":"future","native":{"number":9007199254740993,"text":%q}}`,
				sequence, spec.identity, spec.id, payload)))
		}
		path := filepath.Join(directory, spec.folder, spec.id+".jsonl")
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(bytes.Join(records, []byte{'\n'}), '\n'), 0600); err != nil {
			t.Fatal(err)
		}
		originals[spec.endpoint], paths[spec.endpoint] = records, path
	}
	store, operator := fixtureAuthority(t)
	engine, err := activefixture.New(t, t.Context(), core.Config{Directory: directory, Control: store})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	f := &capabilityFixture{engine: engine, store: store, operator: operator}
	f.host = httptest.NewServer((&server.Server{Engine: engine, Control: store}).Handler())
	t.Cleanup(f.host.Close)
	return f, workspace, originals, paths
}

func TestJournalHTTPDrainsTerminalBacklogWithIndependentCursors(t *testing.T) {
	f, workspace, originals, _ := journalStreamFixture(t)
	client := f.register(t, workspace, "read")
	for endpoint, records := range originals {
		for _, after := range []int{0, 128, 269, 270} {
			t.Run(fmt.Sprintf("%s/after-%d", endpoint, after), func(t *testing.T) {
				data := f.call(t, client.Token, "GET", fmt.Sprintf("%s/events?after=%d", endpoint, after), nil, 200)
				decoder := json.NewDecoder(bytes.NewReader(data))
				for _, original := range records[after:] {
					var got json.RawMessage
					if err := decoder.Decode(&got); err != nil || !bytes.Equal(got, original) {
						t.Fatalf("terminal backlog lost, reordered or changed an original record: %v", err)
					}
				}
				var extra json.RawMessage
				if err := decoder.Decode(&extra); err != io.EOF {
					t.Fatalf("stream duplicated a record: %v", err)
				}
			})
		}
		f.call(t, client.Token, "GET", endpoint+"/events?after=271", nil, 400)
	}
}

func TestJournalHTTPStatusAndAuthorityDoNotReadEventPayloads(t *testing.T) {
	f, workspace, _, paths := journalStreamFixture(t)
	client := f.register(t, workspace, "read")
	for endpoint, path := range paths {
		if err := os.Truncate(path, 0); err != nil {
			t.Fatal(err)
		}
		f.call(t, client.Token, "GET", endpoint, nil, 200)
		f.call(t, client.Token, "GET", endpoint+"/events", nil, 500)
	}
	foreign := f.register(t, canonicalTestWorkspace(t), "read")
	f.call(t, foreign.Token, "GET", "/v1/runs/R1", nil, 403)
	f.call(t, foreign.Token, "GET", "/v1/processes/P1", nil, 403)
}
