package conn

import (
	"context"
	"testing"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
)

func TestProcessFitRoundTrips(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cfg, dials, taskFile := eraseConfig(t, ctx, false)
	open := make(chan opening, 1)
	go func() { c, err := Open(ctx, cfg, taskFile, p.AttachParams{}); open <- opening{c, err} }()
	e, _, task, _ := serveErase(t, ctx, cfg, dials)
	client := take(t, ctx, open)
	if client.err != nil {
		t.Fatal(client.err)
	}
	defer client.c.Close()
	if task == nil || len(task) != 0 {
		t.Fatalf("offered %v, want no feature", task)
	}
	want := p.ProcessFitParams{Thread: "conversation", Cols: 94, Rows: 40}
	done := make(chan error, 1)
	go func() { done <- client.c.FitProcesses(ctx, want) }()
	msg := e.read(t)
	if msg.Method != p.ProcessFitMethod || unmarshal[p.ProcessFitParams](t, msg.Params) != want {
		t.Fatalf("%s %s", msg.Method, msg.Params)
	}
	e.send(t, p.Message{ID: msg.ID, Result: raw(t, p.Empty{})})
	if err := take(t, ctx, done); err != nil {
		t.Fatal(err)
	}
}
