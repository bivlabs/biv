package hooks

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

type Decision string

const (
	Deny  Decision = "deny"
	Ask   Decision = "ask"
	Allow Decision = "allow"
)

type Diagnostic struct {
	Text     string
	TimedOut bool
}

type Outcome struct {
	Decision                         Decision
	Reason                           string
	Continue                         *bool
	SystemMessage, AdditionalContext string
	UpdatedInput                     json.RawMessage
	Notices                          []Diagnostic
}

func notice(format string, args ...any) Outcome {
	return Outcome{Notices: []Diagnostic{{Text: fmt.Sprintf(format, args...)}}}
}

func parseOutput(event Event, exit int, stdout, stderr []byte) Outcome {
	diagnostic := strings.TrimSpace(string(stderr))
	if exit == 2 {
		return Outcome{Decision: Deny, Reason: diagnostic}
	}
	if exit != 0 {
		return notice("%s hook exited with status %d: %s", event, exit, diagnostic)
	}
	if len(bytes.TrimSpace(stdout)) == 0 {
		return Outcome{}
	}
	var wire struct {
		Decision                                             Decision
		Reason, StopReason, SystemMessage, AdditionalContext string
		Continue                                             *bool
		UpdatedInput                                         json.RawMessage
		HookSpecificOutput                                   struct {
			HookEventName                               Event
			PermissionDecision                          Decision
			PermissionDecisionReason, AdditionalContext string
			UpdatedInput                                json.RawMessage
			Decision                                    *struct {
				Behavior     Decision
				Message      string
				UpdatedInput json.RawMessage
			}
		}
	}
	if err := json.Unmarshal(stdout, &wire); err != nil || bytes.TrimSpace(stdout)[0] != '{' {
		return notice("%s hook returned invalid JSON output", event)
	}
	sp := wire.HookSpecificOutput
	if sp.HookEventName != "" && sp.HookEventName != event {
		return notice("%s hook returned output for %s", event, sp.HookEventName)
	}
	if wire.Decision == "block" {
		wire.Decision = Deny
	}
	out := Outcome{Decision: wire.Decision, Reason: wire.Reason, Continue: wire.Continue,
		SystemMessage: wire.SystemMessage, AdditionalContext: wire.AdditionalContext, UpdatedInput: wire.UpdatedInput}
	if out.Decision != "" && rank(out.Decision) == 0 {
		return notice("%s hook returned unknown decision %q", event, out.Decision)
	}
	out.Reason = join(out.Reason, wire.StopReason)
	if sp.PermissionDecision != "" && rank(sp.PermissionDecision) == 0 {
		return notice("%s hook returned unknown decision %q", event, sp.PermissionDecision)
	}
	out.merge(Outcome{Decision: sp.PermissionDecision, Reason: sp.PermissionDecisionReason,
		AdditionalContext: sp.AdditionalContext, UpdatedInput: sp.UpdatedInput})
	if d := sp.Decision; d != nil {
		if event != PermissionRequest || (d.Behavior != Allow && d.Behavior != Deny) {
			return notice("%s hook returned invalid permission response", event)
		}
		out.merge(Outcome{Decision: d.Behavior, Reason: d.Message, UpdatedInput: d.UpdatedInput})
	}
	return out
}

func rank(d Decision) int {
	switch d {
	case Deny:
		return 3
	case Ask:
		return 2
	case Allow:
		return 1
	default:
		return 0
	}
}

func join(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	return a + "\n" + b
}

func (o *Outcome) merge(b Outcome) {
	if rank(b.Decision) > rank(o.Decision) {
		o.Decision = b.Decision
	}
	o.Reason = join(o.Reason, b.Reason)
	o.AdditionalContext = join(o.AdditionalContext, b.AdditionalContext)
	o.SystemMessage = join(o.SystemMessage, b.SystemMessage)
	if b.Continue != nil && (o.Continue == nil || !*b.Continue) {
		o.Continue = b.Continue
	}
	if b.UpdatedInput != nil {
		o.UpdatedInput = b.UpdatedInput
	}
	o.Notices = append(o.Notices, b.Notices...)
}
