package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestCommandOutputCancellationAfterFirstWriteRetainsObservedBytes(t *testing.T) {
	e, r := commandFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, ex := e.runExecutor(ctx, e.runs[r.ID].journal, r, r.Request)
	report := ex.CommandOutput
	ex.CommandOutput = func(id string, p []byte, n int64) error {
		cancel()
		return report(id, p, n)
	}
	out, err := workspaceBinding(t, ex).Execute(ctx, commandCall(t, "run_command", map[string]any{"argv": []string{"/bin/sh", "-c", "printf before; exec sleep 20"}, "timeout_seconds": 5}))
	var a archivedResult
	if !errors.Is(err, context.Canceled) || json.Unmarshal([]byte(out), &a) != nil || a.Ref == nil || a.State != "partial" || a.Exit != nil {
		t.Fatalf("cancelled: %s %v", out, err)
	}
	got, err := readArchived(t, e, r, "current", *a.Ref, 0)
	if err != nil || string(got.Data) != "before" || !got.EOF {
		t.Fatalf("cancelled data: %v", err)
	}
}

func TestCommandOutputPartialWhenTerminationOrWaitDelayPreventsDrain(t *testing.T) {
	for _, tc := range []struct {
		name, script string
		timeout      int
		exit         *int
	}{
		{"timeout", "printf before; exec sleep 20", 1, nil},
		{"wait_delay", "printf before; sleep 3 & exit 0", 10, new(int)},
		{"failed_wait_delay", "printf before; sleep 3 & exit 7", 10, new(7)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, r := commandFixture(t)
			a, err := captureCommand(t, e, r, tc.script, tc.timeout)
			if err == nil || a.Ref == nil || a.State != "partial" || (tc.exit == nil) != (a.Exit == nil) ||
				tc.exit != nil && *a.Exit != *tc.exit || tc.name == "timeout" && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("interrupted output %+v: %v", a, err)
			}
			got, err := readArchived(t, e, r, "current", *a.Ref, 0)
			if err != nil || !got.EOF || got.State != "partial" || string(got.Data) != "before" {
				t.Fatalf("partial read: %+v %v", got, err)
			}
		})
	}
}

func TestCommandOutputPersistenceFailureNeverClaimsCompleteOrMasksExit(t *testing.T) {
	for _, script := range []string{"exit 0", "printf failure; exit 6"} {
		t.Run(fmt.Sprint(len(script)), func(t *testing.T) {
			e, r := commandFixture(t)
			j := e.runs[r.ID].journal
			path := j.file.Name()
			if err := j.file.Close(); err != nil {
				t.Fatal(err)
			}
			f, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			j.file = f
			a, err := captureCommand(t, e, r, script, 5)
			if err == nil || a.Ref != nil || a.State != "unavailable" || a.Exit == nil ||
				script == "exit 0" && *a.Exit != 0 || script != "exit 0" && (*a.Exit != 6 || a.Output != "failure" || !strings.Contains(err.Error(), "status 6")) {
				t.Fatalf("false acknowledgment or masked exit: %+v %v", a, err)
			}
		})
	}
}
