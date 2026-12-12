package desktoptools

import (
	"context"
	"testing"

	"github.com/bivlabs/biv/core/internal/desktop"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

func TestComputerPermissionOpensWithoutAsking(t *testing.T) {
	ctx := limited(t)
	p := newPeer(t, desktop.Permissions{})
	var ctl desktop.Controller
	turn := ctl.Turn(p, p.dir, "one")
	var notices []protocol.ComputerNotice
	turn.Notice = func(n protocol.ComputerNotice) error { notices = append(notices, n); return nil }
	asked := 0
	h := &Handlers{Turn: turn, Consent: hostsConsent(t, ctx, p.dir), Question: func(context.Context, provider.ToolCall) (string, error) {
		asked++
		return `{"choices":["allow"]}`, nil
	}}
	if _, err := h.authorize(ctx, "example.notes", true); err == nil {
		t.Fatal("Screen Recording was granted without a terminal restart")
	}
	if err := turn.End(ctx); err != nil {
		t.Fatal(err)
	}
	if asked != 0 {
		t.Fatalf("asked %d questions before opening a settings pane", asked)
	}
	if p.history() != "[permissions/open:accessibility permissions/open:screen_recording]" {
		t.Fatal(p.history())
	}
	if len(notices) == 0 || notices[0] != (protocol.ComputerNotice{Event: "accessibility_opened", Subject: "Host"}) {
		t.Fatal(notices)
	}
}
