package screen

import (
	"errors"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/items"
	"github.com/bivlabs/biv/internal/screen/parts"
)

type routeRefusedState struct {
	report *p.RouteReport
	notice string
}

func init() {
	register(feature{name: "route-refused", rank: 30, submitted: routeRefusedSubmitted})
}

func routeRefusedSubmitted(m *Model, r submitResult) tea.Cmd {
	s := slot[routeRefusedState](m)
	*s = routeRefusedState{}
	var fault *p.Error
	if errors.As(r.err, &fault) && fault.Data != nil && fault.Data.Route != nil && m.notice != "" {
		*s = routeRefusedState{report: fault.Data.Route, notice: m.notice}
	}
	return nil
}

func routeRefusedRows(m *Model, f parts.Frame) []string {
	s := slot[routeRefusedState](m)
	if s.report == nil || s.notice != m.notice {
		return nil
	}
	return parts.RouteReportNote(f, items.RouteReportInput(*s.report, m.now(), m.options.Language))
}
