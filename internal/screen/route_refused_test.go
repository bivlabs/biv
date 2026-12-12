package screen

import (
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/items"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/charmbracelet/x/ansi"
)

func TestRouteRefusedDrawsTheReportInTheNoticePlace(t *testing.T) {
	now := time.Date(2026, 11, 28, 1, 0, 0, 0, time.UTC)
	reset := now.Add(5 * time.Hour)
	route := &p.RouteReport{Asked: "openai", Why: "both_stopped", ResetAt: &reset, Choices: []string{"wait_for_reset", "change_plan"}}
	start := &p.TurnStartParams{RequestKey: "key", Thread: "thread", Text: "build it"}
	fault := &p.Error{Code: p.CodeBiv, Message: "refused", Data: &p.ErrorData{Kind: "limit.plan_window_used", Message: "both stopped", Route: route}}
	m := New(Options{Clock: func() time.Time { return now }}, nil)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.Update(submitResult{start: start, err: fault})
	if m.notice == "" || m.retryStart != nil {
		t.Fatalf("notice %q, retry %v", m.notice, m.retryStart)
	}
	want := parts.RouteReportNote(m.frame, items.RouteReportInput(*route, now, m.options.Language))
	got := routeRefusedRows(m, m.frame)
	if len(want) == 0 || !slices.Equal(got, want) {
		t.Fatalf("rows %q, want %q", got, want)
	}
	view := ansi.Strip(m.View().Content)
	for _, row := range want {
		if !strings.Contains(view, strings.TrimSpace(ansi.Strip(row))) {
			t.Fatalf("view lacks %q:\n%s", ansi.Strip(row), view)
		}
	}
	m.notice = "later"
	if routeRefusedRows(m, m.frame) != nil {
		t.Fatal("the report outlived its notice")
	}
	plain := New(Options{Clock: func() time.Time { return now }}, nil)
	plain.Update(submitResult{start: start, err: &p.Error{Code: p.CodeBiv, Data: &p.ErrorData{Kind: "limit.plan_window_used", Message: "stopped"}}})
	if plain.notice != "stopped" || routeRefusedRows(plain, plain.frame) != nil {
		t.Fatalf("plain refusal %q", plain.notice)
	}
}
