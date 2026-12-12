package conn

import (
	"bufio"
	"context"
	"errors"
	"net"
	"path/filepath"
	"testing"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
)

func eraseConfig(t *testing.T, ctx context.Context, pairing bool) (Config, chan net.Conn, string) {
	t.Helper()
	dials := make(chan net.Conn, 4)
	cfg := Config{Workspace: t.TempDir(), Socket: filepath.Join(t.TempDir(), "rpc"), Pairing: pairing,
		Wait: func(ctx context.Context, _ time.Duration) error { return ctx.Err() },
		Dial: func(context.Context, string, string) (net.Conn, error) {
			select {
			case c := <-dials:
				return c, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}}
	if pairing {
		cfg.DecisionFile = credential(t, cfg.Socket, "private-fixture-management")
	}
	return cfg, dials, credential(t, cfg.Socket, "private-fixture-task")
}

func serveErase(t *testing.T, ctx context.Context, cfg Config, dials chan<- net.Conn) (e, m peer, task, decision []p.Feature) {
	t.Helper()
	end, _ := ctx.Deadline()
	pipe := func() peer {
		client, server := net.Pipe()
		t.Cleanup(func() { client.Close(); server.Close() })
		server.SetDeadline(end)
		dials <- client
		return peer{server, bufio.NewReader(server)}
	}
	e = pipe()
	msg := e.read(t)
	if msg.Method != "session/initialize" {
		t.Fatal(msg.Method)
	}
	task = unmarshal[p.InitializeParams](t, msg.Params).Features
	e.send(t, p.Message{ID: msg.ID, Result: raw(t, p.InitializeResult{Protocol: Version, Incarnation: "boot", Features: p.Features})})
	if cfg.DecisionFile != "" {
		if msg = e.read(t); msg.Method != "approval/pair" {
			t.Fatal(msg.Method)
		}
		e.send(t, p.Message{ID: msg.ID, Result: raw(t, p.ApprovalPairResult{Workspace: cfg.Workspace, Challenge: "fresh"})})
		m = pipe()
		msg = m.read(t)
		decision = unmarshal[p.InitializeParams](t, msg.Params).Features
		m.send(t, p.Message{ID: msg.ID, Result: raw(t, p.InitializeResult{Protocol: Version, Incarnation: "boot", Features: p.Features})})
	}
	if msg = e.read(t); msg.Method != "session/attach" {
		t.Fatal(msg.Method)
	}
	e.send(t, p.Message{ID: msg.ID, Result: raw(t, p.AttachResult{Mode: p.AttachSnapshot, Snapshot: &p.Snapshot{}, Incarnation: "boot"})})
	return e, m, task, decision
}

func TestMemoryControlNeedsPairing(t *testing.T) {
	for _, tc := range []struct {
		name               string
		pairing, available bool
	}{
		{"unpaired", false, false},
		{"paired", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			cfg, dials, taskFile := eraseConfig(t, ctx, tc.pairing)
			open := make(chan opening, 1)
			go func() { c, err := Open(ctx, cfg, taskFile, p.AttachParams{}); open <- opening{c, err} }()
			_, _, task, decision := serveErase(t, ctx, cfg, dials)
			client := take(t, ctx, open)
			if client.err != nil {
				t.Fatal(client.err)
			}
			defer client.c.Close()
			if task == nil || len(task) != 0 || len(decision) != 0 || client.c.MemoryEraseAvailable() != tc.available {
				t.Fatalf("task %v decision %v available %t", task, decision, client.c.MemoryEraseAvailable())
			}
			if tc.available {
				return
			}
			if _, _, err := client.c.PreviewErase(ctx, p.MemoryControlRef{Turn: "turn", Scope: "user"}); !errors.Is(err, ErrPairingRequired) {
				t.Fatalf("preview without memory control: %v", err)
			}
			if _, err := client.c.ConfirmErase(ctx, "digest"); !errors.Is(err, ErrPairingRequired) {
				t.Fatalf("confirm without memory control: %v", err)
			}
		})
	}
}

func TestMemoryEraseStaysOnTheConnectionsThatPreviewedIt(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cfg, dials, taskFile := eraseConfig(t, ctx, true)
	open := make(chan opening, 1)
	go func() { c, err := Open(ctx, cfg, taskFile, p.AttachParams{}); open <- opening{c, err} }()
	e, m, _, _ := serveErase(t, ctx, cfg, dials)
	client := take(t, ctx, open)
	if client.err != nil {
		t.Fatal(client.err)
	}
	defer client.c.Close()
	ref := p.MemoryControlRef{Turn: "erase-turn", Scope: "user"}
	keys := []p.MemoryControlKey{{Scope: "user", ID: "color"}}
	type previewed struct {
		preview p.MemoryErasePreview
		notes   []p.MemoryControlNote
		err     error
	}
	done := make(chan previewed, 1)
	go func() {
		preview, notes, err := client.c.PreviewErase(ctx, ref)
		done <- previewed{preview, notes, err}
	}()
	for _, method := range []string{"memory/previewErase", "memory/listNotes"} {
		msg := e.read(t)
		if msg.Method != method || unmarshal[p.MemoryControlRef](t, msg.Params) != ref {
			t.Fatalf("%s %s", msg.Method, msg.Params)
		}
		var result any = p.MemoryErasePreview{SHA256: "digest", Keys: keys}
		if method == "memory/listNotes" {
			result = p.MemoryControlList{Notes: []p.MemoryControlNote{{MemoryControlKey: keys[0], Revision: 1}}}
		}
		e.send(t, p.Message{ID: msg.ID, Result: raw(t, result)})
	}
	if got := take(t, ctx, done); got.err != nil || got.preview.SHA256 != "digest" || len(got.notes) != 1 {
		t.Fatalf("%+v", got)
	}
	confirmed := make(chan error, 1)
	go func() {
		out, err := client.c.ConfirmErase(ctx, "digest")
		if err == nil && len(out.Erased) != 1 {
			err = errors.New("unexpected outcome")
		}
		confirmed <- err
	}()
	msg := m.read(t)
	if msg.Method != p.MemoryEraseConfirmMethod || unmarshal[p.MemoryEraseConfirmation](t, msg.Params).SHA256 != "digest" {
		t.Fatalf("%s %s", msg.Method, msg.Params)
	}
	m.send(t, p.Message{ID: msg.ID, Result: raw(t, p.MemoryEraseOutcome{Erased: keys, Remaining: []p.MemoryControlKey{}})})
	if err := take(t, ctx, confirmed); err != nil {
		t.Fatal(err)
	}

	e.Close()
	serveErase(t, ctx, cfg, dials)
	for attached := 0; attached < 2; {
		if ev := take(t, ctx, client.c.Events()); ev.Attach != nil {
			attached++
		}
	}
	if !client.c.MemoryEraseAvailable() {
		t.Fatal("reconnected pairing is not available")
	}
	if _, err := client.c.ConfirmErase(ctx, "digest"); !errors.Is(err, ErrPairingRequired) {
		t.Fatalf("confirm after replacement: %v", err)
	}
}
