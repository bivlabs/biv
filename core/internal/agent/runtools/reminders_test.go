package runtools_test

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/runtools"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/reminders"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
)

const remindFolder = "/work/shop"

var remindNow = time.Date(2026, 12, 7, 1, 0, 0, 0, time.UTC)

type remindView struct {
	ID    string `json:"id"`
	Next  string `json:"next"`
	Zone  string `json:"zone"`
	State string `json:"state"`
	Here  bool   `json:"here"`
}

func remindTools(t *testing.T, store *reminders.Store, conversation, zone string) *registry.Bound[tools.Assessment] {
	t.Helper()
	snap, err := runtools.BindReminders(registry.New[int, tools.Assessment]().Snapshot(), runtools.ReminderScope{
		Store: store, Workspace: remindFolder, Conversation: conversation, Run: "run-1",
		Now:  func() time.Time { return remindNow },
		Zone: func() (string, error) { return zone, nil }})
	if err != nil {
		t.Fatal(err)
	}
	b, err := snap.Bind(0)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func remindStore(t *testing.T) *reminders.Store {
	t.Helper()
	s, err := reminders.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func remindCall(t *testing.T, b *registry.Bound[tools.Assessment], id, name, args string) (string, error) {
	t.Helper()
	return b.Execute(t.Context(), provider.ToolCall{ID: id, Name: name, Arguments: json.RawMessage(args)})
}

func remindSet(t *testing.T, b *registry.Bound[tools.Assessment], id, args string) remindView {
	t.Helper()
	out, err := remindCall(t, b, id, "set_reminder", args)
	if err != nil {
		t.Fatalf("%s: %v", args, err)
	}
	var v remindView
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func remindLive(t *testing.T, s *reminders.Store) []reminders.Entry {
	t.Helper()
	list, err := s.List(remindFolder)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func TestReminderToolsOffer(t *testing.T) {
	b := remindTools(t, remindStore(t), "c1", "Asia/Seoul")
	var names []string
	for _, d := range b.Definitions() {
		names = append(names, d.Name)
	}
	if !slices.Equal(names, []string{"set_reminder", "list_reminders", "change_reminder"}) {
		t.Fatalf("offer = %v", names)
	}
	for name, want := range map[string]registry.Effects{"set_reminder": registry.Write, "list_reminders": registry.Read, "change_reminder": registry.Write} {
		if op, err := b.Resolve(name); err != nil || op.Effects != want || op.Grant != registry.NoGrant {
			t.Fatalf("%s: %+v %v", name, op.Effects, err)
		}
	}
}

func TestReminderToolsSetInThePersonsZone(t *testing.T) {
	s := remindStore(t)
	b := remindTools(t, s, "c1", "Asia/Seoul")
	got := map[string]time.Time{}
	for id, args := range map[string]string{
		"tomorrow": `{"words":"견적서 보내기","date":"2026-12-08","time":"09:00","repeat":"once"}`,
		"tonight":  `{"words":"빌드 확인","time":"18:00","repeat":"daily"}`,
		"soon":     `{"words":"물 마시기","in_minutes":30,"repeat":"once"}`,
		"monday":   `{"words":"빌드 확인","date":"2026-12-14","time":"08:30","repeat":"weekly","weekday":"monday"}`,
		"every":    `{"words":"스트레칭","in_minutes":15,"repeat":"every_minutes","every_minutes":45}`,
	} {
		v := remindSet(t, b, id, args)
		if v.Zone != "Asia/Seoul" || v.State != "active" || !v.Here {
			t.Fatalf("%s: %+v", id, v)
		}
		for _, e := range remindLive(t, s) {
			if e.ID == v.ID {
				got[id] = e.First
			}
		}
	}
	want := map[string]time.Time{
		"tomorrow": time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC),
		"tonight":  time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC),
		"soon":     time.Date(2026, 12, 7, 1, 30, 0, 0, time.UTC),
		"monday":   time.Date(2026, 12, 13, 23, 30, 0, 0, time.UTC),
		"every":    time.Date(2026, 12, 7, 1, 15, 0, 0, time.UTC),
	}
	for id, at := range want {
		if !got[id].Equal(at) {
			t.Fatalf("%s: first = %v, want %v", id, got[id], at)
		}
	}
	gap := remindSet(t, remindTools(t, s, "c1", "America/New_York"), "gap",
		`{"words":"x","date":"2027-03-14","time":"02:30","repeat":"once"}`)
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	if gap.Next != time.Date(2027, 3, 14, 2, 30, 0, 0, newYork).Format("2006-01-02 15:04 Mon") {
		t.Fatalf("a wall-clock time the clock change skips: %+v", gap)
	}
}

func TestReminderToolsRefusals(t *testing.T) {
	s := remindStore(t)
	b := remindTools(t, s, "c1", "Asia/Seoul")
	for args, want := range map[string]error{
		`{"words":"x","time":"09:00","repeat":"once"}`:                                          reminders.ErrInvalid,
		`{"words":"x","date":"2027-12-09","time":"09:00","repeat":"once"}`:                      runtools.ErrReminderTooFar,
		`{"words":"x","date":"2026-12-15","time":"09:00","repeat":"weekly","weekday":"monday"}`: runtools.ErrReminderWeekday,
		`{"words":"x","in_minutes":5,"repeat":"every_minutes","every_minutes":10}`:              reminders.ErrInvalid,
		`{"words":"x","in_minutes":5,"time":"09:00","repeat":"once"}`:                           tools.ErrArguments,
		`{"words":" ","in_minutes":5,"repeat":"once"}`:                                          tools.ErrArguments,
		`{"words":"x","date":"2026-12-08","repeat":"once"}`:                                     tools.ErrArguments,
		`{"words":"x","time":"9시","repeat":"once"}`:                                             tools.ErrArguments,
		`{"words":"x","in_minutes":5,"repeat":"once","when":"later"}`:                           tools.ErrArguments,
	} {
		if _, err := remindCall(t, b, "c", "set_reminder", args); !errors.Is(err, want) {
			t.Fatalf("%s: %v, want %v", args, err, want)
		}
	}
	if _, err := remindCall(t, remindTools(t, s, "c1", "Nowhere/Atlantis"), "c", "set_reminder",
		`{"words":"x","in_minutes":5,"repeat":"once"}`); !errors.Is(err, reminders.ErrZone) {
		t.Fatalf("unknown zone: %v", err)
	}
	for args, want := range map[string]error{
		`{"id":"rem-missing","action":"cancel"}`: reminders.ErrNotFound,
		`{"id":"rem-missing","action":"delete"}`: tools.ErrArguments,
	} {
		if _, err := remindCall(t, b, "c", "change_reminder", args); !errors.Is(err, want) {
			t.Fatalf("%s: %v, want %v", args, err, want)
		}
	}
	if live := remindLive(t, s); len(live) != 0 {
		t.Fatalf("a refusal stored %+v", live)
	}
}

func TestReminderToolsReplayAddsOnce(t *testing.T) {
	s := remindStore(t)
	b := remindTools(t, s, "c1", "Asia/Seoul")
	const args = `{"words":"x","in_minutes":60,"repeat":"once"}`
	first, again, other := remindSet(t, b, "call-1", args), remindSet(t, b, "call-1", args), remindSet(t, b, "call-2", args)
	if first.ID != again.ID || first.ID == other.ID || len(remindLive(t, s)) != 2 {
		t.Fatalf("first %s, replay %s, other %s, live %d", first.ID, again.ID, other.ID, len(remindLive(t, s)))
	}
}

func TestReminderToolsListAndChange(t *testing.T) {
	s := remindStore(t)
	mine := remindSet(t, remindTools(t, s, "c1", "Asia/Seoul"), "a", `{"words":"a","date":"2026-12-08","time":"09:00","repeat":"once"}`)
	b := remindTools(t, s, "c2", "Asia/Seoul")
	theirs := remindSet(t, b, "b", `{"words":"b","time":"18:00","repeat":"daily"}`)
	out, err := remindCall(t, b, "l", "list_reminders", `{}`)
	if err != nil {
		t.Fatal(err)
	}
	var list struct {
		Now       string       `json:"now"`
		Zone      string       `json:"zone"`
		Reminders []remindView `json:"reminders"`
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		t.Fatal(err)
	}
	if list.Now != "2026-12-07 10:00 Mon" || list.Zone != "Asia/Seoul" || len(list.Reminders) != 2 ||
		list.Reminders[0].ID != theirs.ID || !list.Reminders[0].Here || list.Reminders[1].ID != mine.ID || list.Reminders[1].Here ||
		list.Reminders[0].Next != "2026-12-07 18:00 Mon" {
		t.Fatalf("list = %+v", list)
	}
	for _, step := range []struct{ action, state string }{{"pause", "paused"}, {"resume", "active"}, {"cancel", "cancelled"}} {
		out, err := remindCall(t, b, step.action, "change_reminder", `{"id":"`+mine.ID+`","action":"`+step.action+`"}`)
		var v remindView
		if err != nil || json.Unmarshal([]byte(out), &v) != nil || v.State != step.state || v.ID != mine.ID {
			t.Fatalf("%s: %s %v", step.action, out, err)
		}
	}
	if live := remindLive(t, s); len(live) != 1 || live[0].ID != theirs.ID {
		t.Fatalf("live after cancel = %+v", live)
	}
}
