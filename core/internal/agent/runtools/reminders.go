package runtools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/reminders"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	p "github.com/bivlabs/biv/core/protocol"
)

var (
	ErrReminderTooFar  = errors.New("a reminder can be at most 366 days ahead; check the year")
	ErrReminderWeekday = errors.New("the date falls on another weekday")
)

type ReminderScope struct {
	Store        *reminders.Store
	Workspace    string
	Conversation string
	Run          string
	Now          func() time.Time
	Zone         func() (string, error)
}

const (
	reminderHorizon   = 366 * 24 * time.Hour
	reminderMaxMinute = 366 * 24 * 60
	reminderListed    = "2006-01-02 15:04 Mon"
)

type reminderSetArgs struct {
	Words        string `json:"words"`
	Date         string `json:"date"`
	Time         string `json:"time"`
	InMinutes    int    `json:"in_minutes"`
	Repeat       string `json:"repeat"`
	EveryMinutes int    `json:"every_minutes"`
	Weekday      string `json:"weekday"`
}

type reminderChangeArgs struct {
	ID     string `json:"id"`
	Action string `json:"action"`
}

type reminderView struct {
	ID           string `json:"id"`
	Words        string `json:"words"`
	Next         string `json:"next"`
	Zone         string `json:"zone"`
	Repeat       string `json:"repeat"`
	EveryMinutes int    `json:"every_minutes,omitempty"`
	State        string `json:"state"`
	Here         bool   `json:"here"`
}

func BindReminders[I any](base registry.Snapshot[I, tools.Assessment], scope ReminderScope) (registry.Snapshot[I, tools.Assessment], error) {
	spec := func(name string, effects registry.Effects, description, parameters string,
		validate func(provider.ToolCall) error, run func(provider.ToolCall) (any, error)) registry.Spec[I, tools.Assessment] {
		return registry.Spec[I, tools.Assessment]{
			Name: name, Source: registry.Source{Kind: registry.Builtin, ID: "loop"}, Item: p.ItemTool, Effects: effects,
			Factory: func(I) (registry.Operation, bool) {
				return registry.Operation{
					Tool:     provider.Tool{Name: name, Description: description, Parameters: json.RawMessage(parameters)},
					Validate: validate,
					Run: func(_ context.Context, call provider.ToolCall) (string, error) {
						if err := validate(call); err != nil {
							return "", err
						}
						out, err := run(call)
						if err != nil {
							return "", err
						}
						raw, err := json.Marshal(out)
						return string(raw), err
					},
				}, true
			},
		}
	}
	var example I
	return base.Extend(example,
		spec("set_reminder", registry.Write,
			"Use only when the user asks to be reminded of something later. Give their words, and the first time as a date and 24-hour time on their own clock (or in_minutes for \"in 30 minutes\"); Biv works out the instant in their time zone. For a weekly reminder pass the weekday you mean, and Biv checks the date falls on it. Then tell the user in one line what you set and when, from the result.",
			`{"type":"object","properties":{"words":{"type":"string","maxLength":2000},"date":{"type":"string","description":"YYYY-MM-DD on the user's clock; today when left out"},"time":{"type":"string","description":"HH:MM, 24-hour, on the user's clock"},"in_minutes":{"type":"integer","minimum":1},"repeat":{"type":"string","enum":["once","daily","weekly","every_minutes"]},"every_minutes":{"type":"integer","minimum":15,"maximum":10080},"weekday":{"type":"string","enum":["monday","tuesday","wednesday","thursday","friday","saturday","sunday"]}},"required":["words","repeat"],"additionalProperties":false}`,
			func(call provider.ToolCall) error { _, err := reminderSetParse(call); return err },
			func(call provider.ToolCall) (any, error) {
				args, _ := reminderSetParse(call)
				return scope.set(call.ID, args)
			}),
		spec("list_reminders", registry.Read,
			"Lists the reminders of this folder with the current time on the user's clock, soonest first. here marks the ones set in this conversation. Use it before changing a reminder, to find its id.",
			`{"type":"object","properties":{},"additionalProperties":false}`,
			func(call provider.ToolCall) error { return reminderDecode(call, "list_reminders", &struct{}{}) },
			func(provider.ToolCall) (any, error) { return scope.list() }),
		spec("change_reminder", registry.Write,
			"Pauses, resumes or cancels one reminder by its id from list_reminders, only when the user asks. \"That one\" is the newest reminder set in this conversation. When the user's words fit more than one reminder equally, change none and ask which one they mean.",
			`{"type":"object","properties":{"id":{"type":"string"},"action":{"type":"string","enum":["pause","resume","cancel"]}},"required":["id","action"],"additionalProperties":false}`,
			func(call provider.ToolCall) error { _, err := reminderChangeParse(call); return err },
			func(call provider.ToolCall) (any, error) {
				args, _ := reminderChangeParse(call)
				return scope.change(args)
			}),
	)
}

func reminderDecode(call provider.ToolCall, name string, into any) error {
	if call.Name != name {
		return tools.ErrArguments
	}
	if len(bytes.TrimSpace(call.Arguments)) == 0 {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(call.Arguments))
	d.DisallowUnknownFields()
	if d.Decode(into) != nil || d.More() {
		return tools.ErrArguments
	}
	return nil
}

func reminderSetParse(call provider.ToolCall) (reminderSetArgs, error) {
	var a reminderSetArgs
	if err := reminderDecode(call, "set_reminder", &a); err != nil {
		return a, err
	}
	a.Words = strings.TrimSpace(a.Words)
	clock := a.Time != "" || a.Date != ""
	if a.Words == "" || clock == (a.InMinutes != 0) || clock && a.Time == "" ||
		a.InMinutes < 0 || a.InMinutes > reminderMaxMinute || a.Weekday != "" && reminderWeekday(a.Weekday) < 0 {
		return a, tools.ErrArguments
	}
	return a, nil
}

func reminderChangeParse(call provider.ToolCall) (reminderChangeArgs, error) {
	var a reminderChangeArgs
	if err := reminderDecode(call, "change_reminder", &a); err != nil {
		return a, err
	}
	if a.ID == "" || a.Action != "pause" && a.Action != "resume" && a.Action != "cancel" {
		return a, tools.ErrArguments
	}
	return a, nil
}

func reminderWeekday(name string) time.Weekday {
	for d := time.Sunday; d <= time.Saturday; d++ {
		if strings.EqualFold(d.String(), name) {
			return d
		}
	}
	return -1
}

func (a reminderSetArgs) first(now time.Time, loc *time.Location) (time.Time, error) {
	if a.InMinutes > 0 {
		return now.Add(time.Duration(a.InMinutes) * time.Minute).Truncate(time.Minute), nil
	}
	date := a.Date
	if date == "" {
		date = now.In(loc).Format(time.DateOnly)
	}
	at, err := time.ParseInLocation("2006-01-02 15:04", date+" "+a.Time, loc)
	if err != nil {
		return time.Time{}, tools.ErrArguments
	}
	return at, nil
}

func (s ReminderScope) set(callID string, a reminderSetArgs) (reminderView, error) {
	zone, err := s.Zone()
	if err != nil {
		return reminderView{}, err
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return reminderView{}, fmt.Errorf("%w: %v", reminders.ErrZone, err)
	}
	now := s.Now()
	first, err := a.first(now, loc)
	if err != nil {
		return reminderView{}, err
	}
	if first.After(now.Add(reminderHorizon)) {
		return reminderView{}, ErrReminderTooFar
	}
	if want := reminderWeekday(a.Weekday); a.Weekday != "" && first.In(loc).Weekday() != want {
		return reminderView{}, fmt.Errorf("%w: %s is a %s, not a %s; pick the date again",
			ErrReminderWeekday, first.In(loc).Format(time.DateOnly), first.In(loc).Weekday(), want)
	}
	sum := sha256.Sum256([]byte(s.Run + "/" + callID))
	e, err := s.Store.Add(reminders.Draft{ID: "rem-" + hex.EncodeToString(sum[:12]), Workspace: s.Workspace,
		Conversation: s.Conversation, Words: a.Words, First: first, Zone: zone,
		Recurrence: reminders.Recurrence{Repeat: reminders.Repeat(a.Repeat), Minutes: a.EveryMinutes}}, now)
	if err != nil {
		return reminderView{}, err
	}
	return s.view(e), nil
}

func (s ReminderScope) list() (any, error) {
	entries, err := s.Store.List(s.Workspace)
	if err != nil {
		return nil, err
	}
	zone, err := s.Zone()
	loc, loadErr := time.LoadLocation(zone)
	if err != nil || loadErr != nil {
		zone, loc = "UTC", time.UTC
	}
	views := make([]reminderView, 0, len(entries))
	for _, e := range entries {
		views = append(views, s.view(e))
	}
	return struct {
		Now       string         `json:"now"`
		Zone      string         `json:"zone"`
		Reminders []reminderView `json:"reminders"`
	}{s.Now().In(loc).Format(reminderListed), zone, views}, nil
}

func (s ReminderScope) change(a reminderChangeArgs) (reminderView, error) {
	act := map[string]func(string, string, time.Time) (reminders.Entry, error){
		"pause": s.Store.Pause, "resume": s.Store.Resume, "cancel": s.Store.Cancel}[a.Action]
	e, err := act(s.Workspace, a.ID, s.Now())
	if err != nil {
		return reminderView{}, err
	}
	return s.view(e), nil
}

func (s ReminderScope) view(e reminders.Entry) reminderView {
	next := e.Next.UTC()
	if loc, err := time.LoadLocation(e.Zone); err == nil {
		next = next.In(loc)
	}
	return reminderView{ID: e.ID, Words: e.Words, Next: next.Format(reminderListed), Zone: e.Zone,
		Repeat: string(e.Recurrence.Repeat), EveryMinutes: e.Recurrence.Minutes, State: string(e.State),
		Here: e.Conversation == s.Conversation}
}
