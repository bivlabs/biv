package items

import (
	"time"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
)

func RouteReportInput(r p.RouteReport, now time.Time, language string) parts.RouteReport {
	in := parts.RouteReport{Asked: r.Asked, Ran: r.Ran, Model: r.Model, Why: r.Why, Retries: r.Retries, Choices: r.Choices}
	if r.ResetAt != nil {
		in.ResetAt = parts.ResetTime(parts.Words(language), *r.ResetAt, now)
	}
	return in
}
