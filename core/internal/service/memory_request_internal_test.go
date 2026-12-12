package service

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/runtools"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestMemoryRequestNeedsTheOwnersLoopTurnAndTheGrant(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "control")
	if err := control.Initialize(dir); err != nil {
		t.Fatal(err)
	}
	store, err := control.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	token, err := control.ReadOperatorToken(dir)
	if err != nil {
		t.Fatal(err)
	}
	operator, err := store.Authenticate(token)
	if err != nil {
		t.Fatal(err)
	}
	principal := func(name string, grants ...string) control.Principal {
		issued, err := store.Register(operator, control.Registration{RequestID: name, ClientName: name, Workspaces: []string{"/"},
			Grants: append([]string{"submit", "read"}, grants...), ExpiresAt: time.Now().Add(time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		who, err := store.Authenticate(issued.Token)
		if err != nil {
			t.Fatal(err)
		}
		return who
	}
	reader, blind := principal("reader", "memory.user.read"), principal("blind")
	owned := core.Request{OwnerInput: &core.OwnerInput{}, Loop: p.LoopRequest{Version: 1}, MemoryScope: "user", Workspace: "/tmp/ws"}
	legacy, unmarked := owned, owned
	legacy.Loop, unmarked.OwnerInput = p.LoopRequest{}, nil
	for _, tc := range []struct {
		name   string
		who    control.Principal
		r      core.Request
		text   string
		action string
		want   string
	}{
		{"list", reader, owned, "what do you remember?", "read", "user"},
		{"no-read-grant", blind, owned, "what do you remember?", "read", ""},
		{"non-loop", reader, legacy, "what do you remember?", "read", ""},
		{"not-owner-input", reader, unmarked, "what do you remember?", "read", ""},
		{"other-text", reader, owned, "remember that I like tables", "read", ""},
	} {
		if got := memoryRequest(tc.who, tc.text, tc.r, runtools.ListInstruction, tc.action); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}
