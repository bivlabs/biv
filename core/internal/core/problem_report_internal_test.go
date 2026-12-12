package core

import (
	"context"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/runtools"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

type problemReportFake struct{}

func (problemReportFake) WriteProblemReport(context.Context, Run, runtools.ProblemReportArgs) (runtools.ProblemReportResult, error) {
	return runtools.ProblemReportResult{}, nil
}

func TestProblemReportIsOfferedOnlyToTheLeadWithoutALimit(t *testing.T) {
	loop := Request{Workspace: t.TempDir(), Mode: "work", Loop: LoopRequest{Version: 1}}
	limited := func(change func(*Request)) Request {
		q := loop
		change(&q)
		return q
	}
	for _, tc := range []struct {
		name     string
		run      Run
		reporter ProblemReporter
		offered  bool
	}{
		{"attended lead", Run{Request: loop}, problemReportFake{}, true},
		{"unattended thread", Run{Attendance: protocol.Unattended, Request: loop}, problemReportFake{}, true},
		{"no reporter", Run{Request: loop}, nil, false},
		{"script", Run{Request: Request{Workspace: loop.Workspace, Mode: "work", Unattended: true}}, problemReportFake{}, false},
		{"reminder", Run{Request: limited(func(q *Request) { q.Reminder = &ReminderOrigin{} })}, problemReportFake{}, false},
		{"helper", Run{ParentRunID: "lead", Request: loop}, problemReportFake{}, false},
		{"without tools", Run{Request: limited(func(q *Request) { q.ToolMask = &ToolMask{} })}, problemReportFake{}, false},
		{"a list without it", Run{Request: limited(func(q *Request) { q.ToolMask = &ToolMask{Tools: []string{"read_file"}} })}, problemReportFake{}, false},
		{"a list with it", Run{Request: limited(func(q *Request) { q.ToolMask = &ToolMask{Tools: []string{"write_problem_report"}} })}, problemReportFake{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := quarantineToolEngine(t)
			e.config.ProblemReports = tc.reporter
			run := tc.run
			run.ID = "offer"
			j := aarJournal(t, run)
			r, executor := e.runExecutor(t.Context(), j, run, run.Request)
			bound, err := r.bindOffer(t.Context(), executor, j, &contextState{})
			if err != nil {
				t.Fatal(err)
			}
			offered := slices.ContainsFunc(bound.Definitions(), func(d provider.Tool) bool { return d.Name == "write_problem_report" })
			if offered != tc.offered {
				t.Fatalf("offered = %t", offered)
			}
		})
	}
}
