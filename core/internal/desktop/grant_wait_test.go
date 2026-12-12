package desktop

import (
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/protocol"
)

func TestTurnGrantWaitTimesOut(t *testing.T) {
	ctx, dir, l := session(t)
	methods := make(chan string, 8)
	c := admitProgram(t, ctx, l, func() {
		conn, r := waitHello(t, ctx, dir, Hello{Hosts: []App{{BundleID: "example.term", Name: "Term"}}})
		go waitServe(conn, r, methods)
	})
	var ctl Controller
	turn := ctl.Turn(admitted(c), dir, "one")
	turn.grantWait = 0
	var notices []protocol.ComputerNotice
	turn.Notice = func(n protocol.ComputerNotice) error { notices = append(notices, n); return nil }
	for range 2 {
		if _, err := turn.Client(ctx, false); err == nil || !strings.Contains(err.Error(), "timed out") {
			t.Fatal(err)
		}
	}
	waitMethod(t, ctx, methods, PermissionsMethod)
	want := []protocol.ComputerNotice{
		{Event: "accessibility_opened", Subject: "Term"},
		{Event: "permission_waiting", Subject: string(Accessibility)},
		{Event: "permission_timed_out", Subject: "Term"},
	}
	if !slices.Equal(notices, want) {
		t.Fatal(notices)
	}
	must(t, turn.End(ctx))
}
