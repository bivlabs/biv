package present

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

type routeFacts struct {
	retries  int
	switchTo string
	resetAt  *time.Time
	report   *protocol.RouteReport
}

func routeRecovery(p *Run, e core.Event) {
	if d := e.Recovery; d != nil && d.Action == "retry" {
		p.route.retries++
	}
}

func RouteOf(p *Run) *protocol.RouteReport { return p.route.report }

func RouteQuiet(r protocol.RouteReport) bool { return r.Why == "retried" && len(r.Choices) == 0 }

func routeEnd(p *Run, e core.Event) {
	r := e.Run
	if p.loop == nil || r.ParentRunID != "" {
		return
	}
	report := buildRouteReport(r.Request, r.Failure, p.route)
	p.route.report = report
	if report == nil || RouteQuiet(*report) {
		return
	}
	shown := *report
	shown.Choices = slices.DeleteFunc(slices.Clone(shown.Choices), func(c string) bool {
		return c == "try_later" && r.Failure != nil && r.Failure.RetrySafe
	})
	if p.route.switchTo == shown.Ran && (shown.Why == "plan_low" || shown.Why == "plan_stopped") && len(shown.Choices) == 0 {
		return
	}
	lang := English
	if p.words == &ko {
		lang = Korean
	}
	item := protocol.Item{ID: protocol.ItemID(string(p.turn.ID) + ":" + strconv.FormatUint(e.Sequence, 10) + ".1"),
		Turn: p.turn.ID, Kind: protocol.ItemNotice, State: protocol.ItemRunning,
		Display: RouteReportDisplay(lang, p.zone, e.Time, shown), Detail: &protocol.ItemDetail{Route: &shown}}
	p.turn.Items = append(p.turn.Items, item)
	p.itemChange(ItemStarted, item)
	p.finish(len(p.turn.Items)-1, protocol.ItemCompleted)
}

var routeWhy = map[string]string{"primary_low": "plan_low", "primary_stopped": "plan_stopped", "primary_unavailable": "signed_out"}

func buildRouteReport(req core.Request, failure *core.RunFailure, f routeFacts) *protocol.RouteReport {
	if req.Auth != provider.OAuth || subscriptionName(req.Provider) == "" {
		return nil
	}
	r := &protocol.RouteReport{Asked: string(req.Provider), Ran: string(req.Provider), Model: req.Model, Retries: f.retries}
	fallback := req.ModelChoice != nil && req.ModelChoice.Candidate == "fallback"
	if fallback {
		r.Asked, r.Why, r.ResetAt = otherSubscription(req.Provider), routeWhy[req.ModelChoice.Reason], f.resetAt
	}
	planStop := failure != nil && failure.FailureReason == "plan_window_used"
	signedOut := failure != nil && (failure.FailureReason == "auth_expired" || failure.FailureReason == "auth_revoked")
	switch {
	case planStop && fallback:
		r.Why, r.Ran, r.ResetAt = "both_stopped", "", earliestReset(r.ResetAt, failure.ResetAt)
	case planStop:
		r.Why, r.Ran, r.ResetAt = "plan_stopped", "", earliestReset(nil, failure.ResetAt)
	case signedOut:
		r.Asked, r.Why, r.Ran = string(req.Provider), "signed_out", ""
	case r.Why == "" && f.retries > 0:
		r.Why = "retried"
		if failure != nil {
			r.Ran = ""
		}
	}
	if r.Why == "" {
		return nil
	}
	if failure == nil {
		if r.Why == "signed_out" {
			r.Choices = []string{"sign_in"}
		}
		return r
	}
	var choices []string
	if planStop && r.ResetAt != nil {
		choices = append(choices, "wait_for_reset")
	}
	if r.Why == "signed_out" {
		choices = append(choices, "sign_in")
	}
	if c := req.ModelChoice; (r.Why == "retried" || signedOut) && c != nil && c.Candidate == "primary" && c.FallbackLeft != nil && *c.FallbackLeft > 0 {
		choices = append(choices, "use_other")
	}
	for _, c := range failure.NextChoices {
		if r.Why == "retried" && c == "retry_same_route_later" {
			choices = append(choices, "try_later")
		}
	}
	if planStop {
		choices = append(choices, "change_plan")
	}
	r.Choices = choices[:min(3, len(choices))]
	return r
}

func AdmissionRouteReport(err error) *protocol.RouteReport {
	var stop *core.PlanLimitStopError
	var off *core.SlotUnavailableError
	switch {
	case errors.As(err, &stop):
		r := &protocol.RouteReport{Why: "both_stopped"}
		primary := false
		for _, route := range stop.Routes {
			if route.Role == "primary" {
				r.Asked, primary = route.Provider, true
			} else if !primary {
				r.Asked = otherSubscription(provider.Name(route.Provider))
			}
			r.ResetAt = earliestReset(r.ResetAt, route.ResetAt)
		}
		r.ResetAt = earliestReset(r.ResetAt, stop.Until)
		switch {
		case !primary && len(stop.Routes) > 0:
			r.Why, r.Choices = "signed_out", []string{"sign_in"}
		case len(stop.Routes) < 2:
			r.Why = "plan_stopped"
		}
		if r.ResetAt != nil {
			r.Choices = append(r.Choices, "wait_for_reset")
		}
		if stop.Other {
			r.Choices = append(r.Choices, "use_other")
		}
		r.Choices = append(r.Choices, "change_plan")
		return r
	case errors.As(err, &off):
		r := &protocol.RouteReport{Why: "signed_out", Choices: []string{"sign_in"}}
		for _, route := range off.Routes {
			if route.Role == "primary" {
				r.Asked = route.Provider
			}
		}
		return r
	}
	return nil
}

func otherSubscription(id provider.Name) string {
	if id == provider.OpenAI {
		return string(provider.Anthropic)
	}
	return string(provider.OpenAI)
}

func earliestReset(a, b *time.Time) *time.Time {
	if b == nil || a != nil && !b.Before(*a) {
		return a
	}
	at := *b
	return &at
}

func RouteReportWords(lang Lang, zone *time.Location, now time.Time, r protocol.RouteReport) (said string, choices []string) {
	words := &en
	if lang == Korean {
		words = &ko
	}
	fill := func(k phrase, args ...string) string {
		s := cmp.Or(words[k].Summary, words[k].Next)
		for i, a := range args {
			s = strings.ReplaceAll(s, "#"+strconv.Itoa(i+1), a)
		}
		return s
	}
	asked, ran := subscriptionName(provider.Name(r.Asked)), subscriptionName(provider.Name(r.Ran))
	askedTarget, ranTarget := withModel(asked, r.Model), withModel(ran, r.Model)
	switch {
	case r.Why == "plan_low":
		said = fill(routePlanLowMoved, asked, ranTarget)
	case r.Why == "plan_stopped" && ran != "":
		said = fill(routePlanStoppedMoved, asked, ranTarget)
	case r.Why == "plan_stopped" && asked != "":
		said = fill(routePlanStoppedHalted, askedTarget)
	case r.Why == "plan_stopped":
		said = fill(routePlanStoppedHaltedPlain)
	case r.Why == "signed_out" && ran != "":
		said = fill(routeSignedOutMoved, asked, ranTarget)
	case r.Why == "signed_out" && asked != "":
		said = fill(routeSignedOutAsked, askedTarget)
	case r.Why == "signed_out":
		said = fill(routeSignedOutNone)
	case r.Why == "both_stopped" && asked != "":
		said = fill(routeBothAsked, askedTarget)
	case r.Why == "both_stopped":
		said = fill(routeBothPlain)
	case r.Why == "retried" && r.Retries == 1:
		said = fill(routeRetriedOnce, cmp.Or(ranTarget, askedTarget))
	case r.Why == "retried" && r.Retries > 1:
		said = fill(routeRetriedMany, cmp.Or(ranTarget, askedTarget), strconv.Itoa(r.Retries))
	case r.Why == "retried":
		said = fill(routeRetried, cmp.Or(ranTarget, askedTarget))
	}
	for _, c := range r.Choices {
		switch {
		case c == "wait_for_reset" && r.ResetAt != nil:
			choices = append(choices, fill(routeWaitAt, routeWhen(words, *r.ResetAt, now, zone)))
		case c == "wait_for_reset":
			choices = append(choices, fill(routeWait))
		case c == "use_other":
			choices = append(choices, fill(routeUseOther))
		case c == "sign_in":
			choices = append(choices, fill(routeSignIn, "/login"))
		case c == "change_plan":
			choices = append(choices, fill(routeChangePlan))
		case c == "try_later":
			choices = append(choices, fill(routeTryLater))
		}
	}
	return said, choices
}

func RouteReportText(said string, choices []string) string {
	return strings.Join(append([]string{said}, choices...), "\n")
}

func RouteReportDisplay(lang Lang, zone *time.Location, now time.Time, r protocol.RouteReport) protocol.Display {
	said, choices := RouteReportWords(lang, zone, now, r)
	d := en[routeTitle]
	if lang == Korean {
		d = ko[routeTitle]
	}
	d.Done, d.Summary = d.Title, routeWrap(said, 88)
	for _, c := range choices {
		next := strings.TrimSpace(d.Next + " " + c)
		if routeCells(next) > 88 {
			break
		}
		d.Next = next
	}
	return d
}

func routeCells(s string) int {
	n := 0
	for _, r := range s {
		n += max(0, runeCells(r))
	}
	return n
}

func routeWrap(s string, width int) string {
	var lines []string
	line := ""
	for _, w := range strings.Fields(s) {
		if line != "" && routeCells(line+" "+w) > width {
			lines, line = append(lines, line), w
			continue
		}
		line = strings.TrimSpace(line + " " + w)
	}
	return strings.Join(append(lines, line), "\n")
}

func withModel(name, model string) string {
	if name == "" || model == "" {
		return name
	}
	return name + " (" + model + ")"
}

func routeWhen(words *phrases, at, now time.Time, zone *time.Location) string {
	t, n := at.In(zone), now.In(zone)
	hour := t.Format("15:04")
	if t.Minute() == 0 {
		hour = fmt.Sprintf("%02d:00", t.Hour())
		if words == &ko {
			hour = fmt.Sprintf("%d시", t.Hour())
		}
	}
	if t.Year() == n.Year() && t.YearDay() == n.YearDay() {
		return hour
	}
	day := t.Format("Mon")
	if words == &ko {
		day = [...]string{"일요일", "월요일", "화요일", "수요일", "목요일", "금요일", "토요일"}[t.Weekday()]
	}
	return day + " " + hour
}
