package rpc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestRecordedProcessCleanup(t *testing.T) {
	model := streamingFunc{fn: func(context.Context, func(string) error) (provider.Turn, error) {
		return provider.Turn{Text: "Done."}, nil
	}}
	r := newRecording(t, serveRecording(t, model))
	r.seed(t, "Notes", true)
	if err := syscall.Mkfifo(filepath.Join(r.ws, "input"), 0600); err != nil {
		t.Fatal(err)
	}
	program, err := r.engine.Processes.Start(r.ctx, processes.Owner{RunID: string(r.turn), SessionID: string(r.thread), Workspace: r.ws},
		processes.Start{RequestID: "cat", Argv: []string{"/bin/cat", "input"}})
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("BIV_PROCESS_CLEANUP_RECORDING_UPDATE") == "1" {
		recordProcessCleanup(t, r, program)
	} else {
		r.run(t, "process-cleanup")
	}
}

func recordProcessCleanup(t *testing.T, r *recording, program processes.Record) {
	t.Helper()
	c := r.dial(t)
	var trace bytes.Buffer
	trace.WriteString("{\"conn\":\"a\",\"event\":\"connect\"}\n")
	frame := func(dir string, m p.Message) {
		t.Helper()
		if err := json.NewEncoder(&trace).Encode(map[string]any{"conn": "a", "dir": dir, "msg": m}); err != nil {
			t.Fatal(err)
		}
	}
	call := func(id, method string, params, result any) {
		t.Helper()
		raw, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		c.send(t, id, method, params)
		frame("to_engine", p.Message{JSONRPC: "2.0", ID: id, Method: method, Params: raw})
		m := flowRead(t, c, method)
		if m.ID != id || m.Error != nil {
			t.Fatalf("%s: unexpected response %s: %v", method, m.ID, m.Error)
		}
		frame("to_screen", m)
		if err := json.Unmarshal(m.Result, result); err != nil {
			t.Fatal(err)
		}
	}
	var hello p.InitializeResult
	call("init", "session/initialize", p.InitializeParams{Protocol: p.Version, Client: p.ClientInfo{Name: "Biv", Version: "1"},
		Features: p.Features, Credential: r.issued.Token}, &hello)
	var cut p.AttachResult
	call("attach", "session/attach", p.AttachParams{}, &cut)
	q := p.ProcessCleanupParams{RequestKey: "quit", Workspace: r.ws}
	var stopped, again p.ProcessListResult
	call("cleanup", "process/cleanup", q, &stopped)
	call("again", "process/cleanup", q, &again)
	if cut.Snapshot == nil || len(cut.Snapshot.Threads) != 1 || len(stopped.Processes) != 1 ||
		string(stopped.Processes[0].ID) != program.ID || again.Processes == nil || len(again.Processes) != 0 {
		t.Fatal("expected one thread, its stopped program, and an empty retry")
	}
	thread := cut.Snapshot.Threads[0]
	mask := strings.NewReplacer(r.issued.Token, "test-credential", r.ws, "/work/field-notes",
		hello.Incarnation, "engine-cleanup", string(r.thread), "thread-notes", program.ID, "process-notes",
		thread.CreatedAt.Format(time.RFC3339Nano), "2026-11-26T09:00:00Z",
		thread.UpdatedAt.Format(time.RFC3339Nano), "2026-11-26T09:01:00Z",
		program.CreatedAt.Format(time.RFC3339Nano), "2026-11-26T09:02:00Z")
	if err := os.WriteFile("../../../protocol/testdata/flows/process-cleanup.jsonl", []byte(mask.Replace(trace.String())), 0644); err != nil {
		t.Fatal(err)
	}
}
