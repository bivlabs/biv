package present

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func subscriptionName(id provider.Name) string {
	switch id {
	case provider.OpenAI:
		return "ChatGPT"
	case provider.Anthropic:
		return "Claude"
	}
	return ""
}

func (words *phrases) localTime(at time.Time, zone *time.Location) string {
	t := at.In(zone)
	if words == &ko {
		if t.Minute() == 0 {
			return fmt.Sprintf("%d시", t.Hour())
		}
		return fmt.Sprintf("%d시 %02d분", t.Hour(), t.Minute())
	}
	return t.Format("15:04")
}

func (r *Run) routeSwitch(e core.Event) {
	c := e.RouteChange
	if r.loop == nil || c == nil || c.From.Auth != provider.OAuth || c.To.Auth != provider.OAuth || c.From.Provider == c.To.Provider && !c.AccountChanged {
		return
	}
	from, to := subscriptionName(c.From.Provider), subscriptionName(c.To.Provider)
	if from == "" || to == "" {
		return
	}
	d := r.words[switchUnknown]
	d.Title = strings.ReplaceAll(d.Title, "#3", to)
	if c.ResetsAt != nil {
		d = r.words[switchKnown]
		d.Summary = strings.NewReplacer("#1", from, "#2", r.words.localTime(*c.ResetsAt, r.zone), "#3", to).Replace(d.Summary)
	}
	notice := &p.NoticeDetail{Kind: "route_switch", Provider: string(c.To.Provider), Reason: c.Reason}
	if c.Reason == "limit" {
		r.route.switchTo, r.route.resetAt = string(c.To.Provider), c.ResetsAt
	}
	i := r.start(e.Sequence, p.Item{Kind: p.ItemNotice, Display: d, Detail: &p.ItemDetail{Notice: notice}})
	done := &r.turn.Items[i].Display
	done.Done = d.Summary
	if done.Done == "" {
		done.Done = d.Title
	}
	done.Summary = ""
	r.finish(i, p.ItemCompleted)
}

func SubscriptionWindow(lang Lang, zone *time.Location, w p.QuotaWindow, minutes int) p.QuotaWindow {
	words := &en
	if lang == Korean {
		words = &ko
	}
	name, title := w.Window, subscriptionName(provider.Name(w.Provider))
	switch {
	case name == "five_hour" || minutes == 300 && name == "primary":
		name, title = "five_hour", title+" · "+words[fiveHour].Title
	case name == "seven_day" || minutes == 10080 && name == "secondary":
		name, title = "seven_day", title+" · "+words[weekly].Title
	}
	left := 100 - w.UsedPercent
	share := strconv.FormatFloat(math.Round(left*10)/10, 'f', -1, 64)
	d := words[quotaLeft]
	d.Title = strings.NewReplacer("#1", title, "#2", share).Replace(d.Title)
	if w.ResetsAt != nil {
		d.Summary = strings.ReplaceAll(words[quotaReset].Summary, "#1", words.localTime(*w.ResetsAt, zone))
	}
	w.Window, w.RemainingPercent, w.Display = name, &left, d
	return w
}
