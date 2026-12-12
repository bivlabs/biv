package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestIncompleteAdmissionKeepsItsStructuralKey(t *testing.T) {
	for _, kind := range []string{"graph", "command"} {
		t.Run(kind, func(t *testing.T) {
			e := quarantineEngine(t)
			run := quarantineRun(t, e, "prior", t.TempDir())
			j := e.runs[run.ID].journal
			run.State = Running
			scope := evidence.Scope{GraphPlan: &evidence.GraphPlan{}}
			for i := range 12 {
				name := fmt.Sprintf("%02d%s", i, strings.Repeat("x", 180))
				scope.Paths = append(scope.Paths, name)
				p := filepath.Join(run.Request.Workspace, name)
				if err := os.WriteFile(p, nil, 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Truncate(p, 40<<20); err != nil {
					t.Fatal(err)
				}
			}
			scope.GraphPlan.RequiredInputs = scope.Paths
			run.Request.Evidence = &scope
			if err := j.append(Event{Kind: "state", Run: &run}); err != nil {
				t.Fatal(err)
			}
			o, err := evidence.CaptureStored(t.Context(), run.Request.Workspace, scope, false, t.TempDir())
			if err != nil || o.Complete || len(o.Problems) != 11 {
				t.Fatalf("incomplete capture: %v %v", o.Problems, err)
			}
			record := func() error {
				if kind == "graph" {
					input := GraphRequest{RequestID: "retry", Nodes: []GraphNode{{Task: TaskRequest{RequestID: "new-node"}}}}
					return e.recordGraphAdmissionFailure(j, "g", input, "evidence", incompleteGraphBaseline("new-node", o))
				}
				r := runTools{engine: e, run: run}
				return r.recordCommandAdmission(j, provider.ToolCall{ID: "retry"}, scope, []string{"check"}, incompleteObservation("", o))
			}
			var fp string
			for attempt := range 2 {
				if attempt == 1 {
					o.Problems = []string{"different human diagnosis"}
				}
				err = record()
				got, _, readErr := j.lastAdmission()
				if readErr != nil || got == nil || got.Repeated != attempt+1 || got.Blocked ||
					!errors.Is(err, ErrConflict) || errors.Is(err, errAdmissionNoProgress) {
					t.Fatalf("attempt %d: got %+v: %v / %v", attempt, got, err, readErr)
				}
				if attempt == 1 && (fp != got.Fingerprint || !strings.Contains(got.Cause, o.Problems[0])) {
					t.Fatal("changing only the displayed diagnosis changed the structural key or lost the diagnosis")
				}
				fp = got.Fingerprint
			}
		})
	}
}
