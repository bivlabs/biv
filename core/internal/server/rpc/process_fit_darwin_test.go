//go:build darwin

package rpc_test

import (
	"context"
	"testing"

	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestProcessFitRoundTrips(t *testing.T) {
	model := streamingFunc{fn: func(context.Context, func(string) error) (provider.Turn, error) {
		return provider.Turn{Text: "Done."}, nil
	}}
	r := newRecording(t, serveRecording(t, model))
	r.seed(t, "Notes", true)
	terminal, err := r.engine.Processes.StartFitted(r.ctx, processes.Owner{RunID: string(r.turn), SessionID: string(r.thread), Workspace: r.ws},
		processes.Start{RequestID: "tty", Argv: []string{"/bin/cat"}, PTY: true, Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.engine.Processes.Cancel(terminal.ID); err != nil {
			t.Error(err)
		}
	})
	screen := r.dial(t)
	reply[p.InitializeResult](t, screen, "init", "session/initialize", p.InitializeParams{Protocol: p.Version,
		Client: p.ClientInfo{Name: "Biv", Version: "1"}, Features: p.Features, Credential: r.issued.Token})
	reply[p.Empty](t, screen, "fit", p.ProcessFitMethod, p.ProcessFitParams{Thread: r.thread, Cols: 100, Rows: 30})
	if record, _, err := r.engine.Processes.Status(terminal.ID); err != nil || record.Cols != 100 || record.Rows != 30 {
		t.Fatalf("the conversation's terminal did not follow the screen: %+v %v", record, err)
	}
	screen.send(t, "unknown", p.ProcessFitMethod, p.ProcessFitParams{Thread: "unknown-thread", Cols: 90, Rows: 20})
	if m := flowRead(t, screen, p.ProcessFitMethod); m.ID != "unknown" || m.Error == nil {
		t.Fatalf("an unknown conversation was fitted: %+v", m)
	}
}
