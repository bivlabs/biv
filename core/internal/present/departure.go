package present

import (
	"slices"
	"strings"

	"github.com/bivlabs/biv/core/internal/core"
)

func departureChange(p *Run, e core.Event) {
	l := p.loop
	var rows, followed []string
	if s := e.Brief.Study; s != nil {
		for _, c := range s.Cases {
			if d := c.Departs; d != nil {
				rows = append(rows, strings.Replace(p.words[departureFrom].Title, "#1", c.Name, 1)+": "+d.What+" — "+d.Why)
			} else {
				followed = append(followed, strings.Replace(p.words[departureFollowed].Title, "#1", c.Name, 1)+": "+strings.Join(strings.Fields(c.Takeaway), " "))
			}
		}
	}
	rows = append(rows, followed...)
	if slices.Equal(rows, l.departureRows) {
		return
	}
	l.departureRows = rows
	if l.sourceOpen {
		p.researchNotice(core.Event{Kind: "research_read", ResearchSummary: departureSourceSummary(l)})
	}
}

func departureSourceSummary(l *loopView) *core.ResearchSummary {
	var hosts []string
	for _, address := range l.checks.Sources {
		hosts = append(hosts, core.ResearchHost(address))
	}
	slices.Sort(hosts)
	return &core.ResearchSummary{Count: len(l.checks.Sources), Hosts: slices.Compact(hosts)}
}
