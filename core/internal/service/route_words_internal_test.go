package service

import (
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestRouteWordsLeaveOutWhatTheReceiptSays(t *testing.T) {
	at := time.Date(2026, 11, 28, 6, 0, 0, 0, time.UTC)
	route := &p.RouteReport{Asked: "openai", Why: "retried", Retries: 1, Choices: []string{"use_other", "try_later"}}
	out := p.TurnReceipt{RunReceipt: p.RunReceipt{Report: "stopped", Route: route}, NextChoices: []string{"retry_same_route_later"}}
	routeWords(&out, core.Run{UpdatedAt: at}, time.UTC)
	shown := *route
	shown.Choices = []string{"use_other"}
	if want := "stopped\n\n" + present.RouteReportText(present.RouteReportWords(present.English, time.UTC, at, shown)); out.Report != want {
		t.Fatalf("report %q, want %q", out.Report, want)
	}
	if len(route.Choices) != 2 {
		t.Fatal("the JSON report lost a choice")
	}
	quiet := p.TurnReceipt{RunReceipt: p.RunReceipt{Report: "done", Route: &p.RouteReport{Asked: "openai", Ran: "openai", Why: "retried", Retries: 1}}}
	routeWords(&quiet, core.Run{UpdatedAt: at}, time.UTC)
	if quiet.Report != "done" {
		t.Fatalf("a retry that worked was told: %q", quiet.Report)
	}
}
