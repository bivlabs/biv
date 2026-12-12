package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

func leaveWire(t *testing.T, raw json.RawMessage) map[string]json.RawMessage {
	t.Helper()
	var wire map[string]json.RawMessage
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	return wire
}

func TestPrintNoKeepMarksAndLeavesOnlyItsOwnConversation(t *testing.T) {
	peer, conn := printToolsSetup(t, nil)
	wantLeft := 0
	for i, tc := range []struct {
		flags []string
		keep  bool
	}{
		{nil, true},
		{[]string{"--no-keep"}, false},
		{[]string{"--continue", "--no-keep"}, false},
		{[]string{"--continue"}, true},
	} {
		args := slices.Concat(conn, []string{"-p", "--json"}, tc.flags, []string{"hello"})
		if _, err := printToolsRun(t, args); err != nil || ExitCode(err) != ExitCompleted {
			t.Fatalf("%v: %v", tc.flags, err)
		}
		peer.mu.Lock()
		opened, left := slices.Clone(peer.leaveOpened), slices.Clone(peer.leaveLeft)
		peer.mu.Unlock()
		if len(opened) != i+1 {
			t.Fatalf("%v: %d starts or forks", tc.flags, len(opened))
		}
		mark, marked := leaveWire(t, opened[i])["remove_on_leave"]
		if marked == tc.keep || marked && string(mark) != "true" {
			t.Fatalf("%v: remove_on_leave %s", tc.flags, mark)
		}
		if !tc.keep {
			wantLeft++
		}
		if len(left) != wantLeft {
			t.Fatalf("%v: %d leaves", tc.flags, len(left))
		}
		if !tc.keep && string(leaveWire(t, left[len(left)-1])["thread"]) != `"new"` {
			t.Fatalf("%v: left %s", tc.flags, left[len(left)-1])
		}
	}
}

func TestPrintNoKeepLeaveFailureDoesNotFailTheRun(t *testing.T) {
	peer, conn := printToolsSetup(t, nil)
	peer.mu.Lock()
	peer.leaveRefused, peer.leaveForkMarked = true, true
	peer.mu.Unlock()
	for _, flags := range [][]string{{"--no-keep"}, {"--continue"}} {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		var out, errs bytes.Buffer
		err := Run(ctx, slices.Concat(conn, []string{"-p", "--json"}, flags, []string{"hello"}), Streams{In: strings.NewReader(""), Out: &out, Err: &errs})
		cancel()
		if ExitCode(err) != ExitCompleted || out.Len() == 0 || !strings.Contains(errs.String(), "leave failed") {
			t.Fatalf("%v: exit %d (%v), stdout %q, stderr %q", flags, ExitCode(err), err, out.String(), errs.String())
		}
	}
	peer.mu.Lock()
	defer peer.mu.Unlock()
	if len(peer.leaveLeft) != 2 {
		t.Fatalf("%d leaves", len(peer.leaveLeft))
	}
}

func TestPrintNoKeepRefusedWithResume(t *testing.T) {
	peer, conn := printToolsSetup(t, nil)
	for _, flags := range [][]string{{"-p", "--resume", "--no-keep"}, {"--no-keep"}} {
		if _, err := printToolsRun(t, slices.Concat(conn, flags)); ExitCode(err) != ExitUsage {
			t.Fatalf("%v: exit %d (%v)", flags, ExitCode(err), err)
		}
	}
	peer.mu.Lock()
	defer peer.mu.Unlock()
	if len(peer.leaveOpened) != 0 || len(peer.leaveLeft) != 0 || len(peer.starts) != 0 {
		t.Fatalf("refused input sent %d starts, %d leaves, %d turns", len(peer.leaveOpened), len(peer.leaveLeft), len(peer.starts))
	}
}
