package conn

import (
	"context"
	"errors"
	"testing"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
)

func TestMemoryListCallsGoOnTheTaskConnection(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cfg, dials, taskFile := eraseConfig(t, ctx, true)
	open := make(chan opening, 1)
	go func() { c, err := Open(ctx, cfg, taskFile, p.AttachParams{}); open <- opening{c, err} }()
	e, _, _, _ := serveErase(t, ctx, cfg, dials)
	client := take(t, ctx, open)
	if client.err != nil {
		t.Fatal(client.err)
	}
	defer client.c.Close()
	ref := p.MemoryControlRef{Turn: "list-turn", Scope: "all"}
	change := p.MemoryControlForget{MemoryControlRef: p.MemoryControlRef{Turn: "list-turn", Scope: "user"}, ID: "color", ExpectedRevision: 3}
	key := p.MemoryControlKey{Scope: "user", ID: "color"}

	listed := make(chan error, 1)
	go func() {
		notes, err := client.c.ListRemembered(ctx, ref)
		if err == nil && (len(notes) != 1 || notes[0].Origin != "said") {
			err = errors.New("unexpected notes")
		}
		listed <- err
	}()
	msg := e.read(t)
	if msg.Method != "memory/listRemembered" || unmarshal[p.MemoryControlRef](t, msg.Params) != ref {
		t.Fatalf("%s %s", msg.Method, msg.Params)
	}
	e.send(t, p.Message{ID: msg.ID, Result: raw(t, p.MemoryControlList{Notes: []p.MemoryControlNote{{MemoryControlKey: key, Revision: 3, Origin: "said"}}})})
	if err := take(t, ctx, listed); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		method string
		call   func(context.Context, p.MemoryControlForget) (p.MemoryControlNote, error)
		forgot bool
	}{{"memory/forgetNote", client.c.ForgetNote, true}, {"memory/restoreNote", client.c.RestoreNote, false}, {"memory/keepNote", client.c.KeepNote, false}} {
		done := make(chan error, 1)
		go func() {
			note, err := tc.call(ctx, change)
			if err == nil && (note.Forgotten != tc.forgot || note.Affected != 2 || note.Revision != 4) {
				err = errors.New("unexpected note")
			}
			done <- err
		}()
		msg := e.read(t)
		if msg.Method != tc.method || unmarshal[p.MemoryControlForget](t, msg.Params) != change {
			t.Fatalf("%s %s", msg.Method, msg.Params)
		}
		e.send(t, p.Message{ID: msg.ID, Result: raw(t, p.MemoryControlNote{MemoryControlKey: key, Revision: 4, Forgotten: tc.forgot, Affected: 2})})
		if err := take(t, ctx, done); err != nil {
			t.Fatalf("%s: %v", tc.method, err)
		}
	}
}

func TestMemoryListCallsNeedPairing(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cfg, dials, taskFile := eraseConfig(t, ctx, false)
	open := make(chan opening, 1)
	go func() { c, err := Open(ctx, cfg, taskFile, p.AttachParams{}); open <- opening{c, err} }()
	serveErase(t, ctx, cfg, dials)
	client := take(t, ctx, open)
	if client.err != nil {
		t.Fatal(client.err)
	}
	defer client.c.Close()
	change := p.MemoryControlForget{MemoryControlRef: p.MemoryControlRef{Turn: "list-turn", Scope: "user"}, ID: "color", ExpectedRevision: 3}
	if _, err := client.c.ListRemembered(ctx, p.MemoryControlRef{Turn: "list-turn", Scope: "all"}); !errors.Is(err, ErrPairingRequired) {
		t.Fatalf("list: %v", err)
	}
	if _, err := client.c.ForgetNote(ctx, change); !errors.Is(err, ErrPairingRequired) {
		t.Fatalf("forget: %v", err)
	}
	if _, err := client.c.RestoreNote(ctx, change); !errors.Is(err, ErrPairingRequired) {
		t.Fatalf("restore: %v", err)
	}
	if _, err := client.c.KeepNote(ctx, change); !errors.Is(err, ErrPairingRequired) {
		t.Fatalf("keep: %v", err)
	}
}
