package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
)

type Event string

const (
	SessionStart      Event = "SessionStart"
	SessionEnd        Event = "SessionEnd"
	UserPromptSubmit  Event = "UserPromptSubmit"
	PreToolUse        Event = "PreToolUse"
	PermissionRequest Event = "PermissionRequest"
	PostToolUse       Event = "PostToolUse"
	PreCompact        Event = "PreCompact"
	PostCompact       Event = "PostCompact"
	Stop              Event = "Stop"
)

type Origin string

const (
	User    Origin = "user"
	Project Origin = "project"
	Plugin  Origin = "plugin"
)

type Hook struct {
	Event   Event
	Origin  Origin
	Command string
	Timeout time.Duration
	matcher *regexp.Regexp
	Check   func(context.Context) error
}

func defaultTimeout(e Event) time.Duration {
	switch e {
	case PreToolUse, PostToolUse, PermissionRequest, PreCompact, PostCompact, Stop, SessionStart:
		return 10 * time.Minute
	case UserPromptSubmit:
		return 30 * time.Second
	case SessionEnd:
		return 5 * time.Second
	default:
		return 0
	}
}

func Parse(data []byte, origin Origin) ([]Hook, error) {
	if origin != User && origin != Project && origin != Plugin {
		return nil, fmt.Errorf("unknown hook origin %q", origin)
	}
	var cfg struct {
		Hooks map[Event]json.RawMessage `json:"hooks"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	if cfg.Hooks == nil {
		return nil, fmt.Errorf("missing hooks object")
	}
	var result []Hook
	for _, event := range slices.Sorted(maps.Keys(cfg.Hooks)) {
		if defaultTimeout(event) == 0 {
			return nil, fmt.Errorf("unknown hook event %q", event)
		}
		var groups []struct {
			Matcher string
			Hooks   []struct {
				Type, Command string
				Timeout       *int64
			}
		}
		dec := json.NewDecoder(bytes.NewReader(cfg.Hooks[event]))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&groups); err != nil {
			return nil, fmt.Errorf("%s: %w", event, err)
		}
		for _, group := range groups {
			var matcher *regexp.Regexp
			if group.Matcher != "" && group.Matcher != "*" {
				var err error
				matcher, err = regexp.Compile("^(?:" + group.Matcher + ")$")
				if err != nil {
					return nil, fmt.Errorf("%s matcher: %w", event, err)
				}
			}
			for _, h := range group.Hooks {
				if h.Type != "command" || strings.TrimSpace(h.Command) == "" {
					return nil, fmt.Errorf("%s: expected a nonempty command hook", event)
				}
				d := defaultTimeout(event)
				if h.Timeout != nil {
					if *h.Timeout <= 0 || *h.Timeout > 86400 {
						return nil, fmt.Errorf("%s: timeout must be 1..86400 seconds", event)
					}
					d = time.Duration(*h.Timeout) * time.Second
				}
				result = append(result, Hook{Event: event, Origin: origin, Command: h.Command, Timeout: d, matcher: matcher})
			}
		}
	}
	return result, nil
}
