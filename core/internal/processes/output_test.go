package processes_test

import (
	"testing"

	"github.com/bivlabs/biv/core/internal/processes"
)

func TestOutputLimitPersistsTruncationAndRetainsTheRealExit(t *testing.T) {
	m := manager(t)
	record, err := m.Start(t.Context(), processes.Owner{RunID: "output", SessionID: "session", Workspace: t.TempDir()},
		processes.Start{RequestID: "large", Argv: []string{"/usr/bin/head", "-c", "1048580", "/dev/zero"}, Timeout: 10})
	if err != nil {
		t.Fatal(err)
	}
	view := observe(t, m, record.ID, func(v processes.View) bool { return v.Process.State != processes.Running })
	if view.Process.State != processes.Completed || view.Process.DroppedBytes != 4 || len(output(view)) != 1<<20 {
		t.Fatalf("output ceiling hid bytes or exit status: %+v retained=%d", view.Process, len(output(view)))
	}
	truncated := 0
	for _, event := range view.Events {
		if event.Kind == "output_truncated" {
			truncated++
			if event.Process == nil || event.Process.DroppedBytes == 0 {
				t.Fatal("truncation was not durable before the terminal record")
			}
		}
	}
	if truncated != 1 {
		t.Fatalf("truncation notices = %d", truncated)
	}
}
