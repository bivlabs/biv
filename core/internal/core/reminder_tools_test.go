package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/reminders"
)

type remindScript struct {
	mu      sync.Mutex
	calls   map[string]func() string
	offered map[string]bool
	helper  chan struct{}
}

func (s *remindScript) backend() backend {
	return backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		first := in.Messages[0].Content
		last := in.Messages[len(in.Messages)-1]
		s.mu.Lock()
		defer s.mu.Unlock()
		if last.Role == provider.ToolRole && last.ToolCallID == "spawn" {
			id := regexp.MustCompile(`"id":"([^"]+)","session_id"`).FindStringSubmatch(last.Content)
			if id == nil {
				return provider.Turn{}, fmt.Errorf("spawn result has no run ID")
			}
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "wait", Name: "task_wait", Arguments: json.RawMessage(`{"id":"` + id[1] + `"}`)}}}, nil
		}
		if last.Role != provider.User {
			return provider.Turn{Text: "done"}, nil
		}
		key := last.Content
		if first == "helper work" {
			key = "helper work"
			select {
			case <-s.helper:
			default:
				close(s.helper)
			}
		}
		s.offered[key] = slices.ContainsFunc(in.Tools, func(d provider.Tool) bool { return d.Name == "set_reminder" })
		if key == "spawn" {
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "spawn", Name: "task_spawn", Arguments: json.RawMessage(`{"request_id":"helper","prompt":"helper work","mode":"plan","allow_write":false,"allow_exec":false,"allow_delegate":false,"max_turns":2,"max_tokens":10,"timeout_seconds":5}`)}}}, nil
		}
		if call, ok := s.calls[key]; ok {
			name, args, _ := strings.Cut(call(), " ")
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "call-" + key, Name: name, Arguments: json.RawMessage(args)}}}, nil
		}
		return provider.Turn{Text: "done"}, nil
	}}
}

func remindEngine(t *testing.T, adapter provider.Backend, now time.Time) (*core.Engine, *reminders.Store) {
	t.Helper()
	store, err := reminders.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	config := core.Config{Directory: t.TempDir(), Credentials: credentials{}, Reminders: store,
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}, Clock: func() time.Time { return now }}
	engine, err := newTestEngine(t, t.Context(), fixtureConfig(t, config))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	return engine, store
}

func remindFixture(t *testing.T, calls map[string]func() string) (*core.Engine, *reminders.Store, *remindScript, time.Time) {
	t.Helper()
	t.Setenv("TZ", "Asia/Seoul")
	now := time.Now().UTC().Truncate(time.Second)
	script := &remindScript{calls: calls, offered: map[string]bool{}, helper: make(chan struct{})}
	e, store := remindEngine(t, script.backend(), now)
	return e, store, script, now
}

func TestRemindersSetListCancelInWords(t *testing.T) {
	seoul, err := time.LoadLocation("Asia/Seoul")
	if err != nil {
		t.Fatal(err)
	}
	var tomorrow, made string
	e, store, _, now := remindFixture(t, map[string]func() string{
		"set": func() string {
			return `set_reminder {"words":"견적서 보내기","date":"` + tomorrow + `","time":"09:00","repeat":"once"}`
		},
		"list":   func() string { return "list_reminders {}" },
		"cancel": func() string { return `change_reminder {"id":"` + made + `","action":"cancel"}` },
	})
	tomorrow = now.In(seoul).AddDate(0, 0, 1).Format(time.DateOnly)
	set := nameRequest(t, "set", "set")
	run := offerRun(t, e, set)
	res := nameResult(t, e, run)
	var set1 struct {
		ID   string `json:"id"`
		Zone string `json:"zone"`
	}
	if res.IsError || json.Unmarshal([]byte(res.Content), &set1) != nil || set1.Zone != "Asia/Seoul" {
		t.Fatalf("set: %+v", res)
	}
	made = set1.ID
	live, err := store.List(set.Workspace)
	day, _ := time.ParseInLocation(time.DateOnly, tomorrow, seoul)
	if err != nil || len(live) != 1 || live[0].ID != made || live[0].Conversation != string(run.SessionID) ||
		!live[0].First.Equal(day.Add(9*time.Hour)) {
		t.Fatalf("stored %+v, %v", live, err)
	}

	list := nameRequest(t, "list", "list")
	list.Workspace, list.SessionID = set.Workspace, run.SessionID
	res = nameResult(t, e, offerRun(t, e, list))
	var listed struct {
		Reminders []struct {
			ID   string `json:"id"`
			Here bool   `json:"here"`
		} `json:"reminders"`
	}
	if res.IsError || json.Unmarshal([]byte(res.Content), &listed) != nil || len(listed.Reminders) != 1 ||
		listed.Reminders[0].ID != made || !listed.Reminders[0].Here {
		t.Fatalf("list: %+v", res)
	}

	cancel := nameRequest(t, "cancel", "cancel")
	cancel.Workspace = set.Workspace
	if res = nameResult(t, e, offerRun(t, e, cancel)); res.IsError {
		t.Fatalf("cancel: %+v", res)
	}
	if live, err := store.List(set.Workspace); err != nil || len(live) != 0 {
		t.Fatalf("after cancel %+v, %v", live, err)
	}
}

func TestReminderTurnHelperRunsWithoutReminderOrigin(t *testing.T) {
	e, _, _, now := remindFixture(t, nil)
	spawn := nameRequest(t, "spawn", "spawn")
	spawn.MaxTasks, spawn.MaxTurns = 1, 8
	spawn.Reminder = &core.ReminderOrigin{ID: "rem-helper", Due: now, Missed: 1}
	run := offerRun(t, e, spawn)
	if res := nameResult(t, e, run); res.IsError || run.State != core.Completed || run.Request.Reminder == nil {
		t.Fatalf("reminder turn: state %s, spawn result %+v", run.State, res)
	}
	var helpers []core.Run
	for _, r := range e.List() {
		if r.ParentRunID == run.ID {
			helpers = append(helpers, r)
		}
	}
	if len(helpers) != 1 || helpers[0].Request.Reminder != nil || helpers[0].State != core.Completed {
		t.Fatalf("helpers = %+v", helpers)
	}
}

func TestReminderTurnPassesModelLimitsCheck(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	script := &remindScript{offered: map[string]bool{}, helper: make(chan struct{})}
	describes := &atomic.Int32{}
	e, _ := remindEngine(t, lookupBackend{backend: script.backend(), window: 100_000, describes: describes}, now)
	turn := nameRequest(t, "turn", "turn")
	turn.MaxTokens = 0
	turn.Reminder = &core.ReminderOrigin{ID: "rem-limits", Due: now, Missed: 1}
	run := offerRun(t, e, turn)
	if run.State != core.Completed || describes.Load() == 0 || run.Request.Reminder == nil {
		t.Fatalf("reminder turn: state %s, error %q, described %d times", run.State, run.Error, describes.Load())
	}
}

func TestReminderToolsOfferedToTopLevelLoopRunsOnly(t *testing.T) {
	e, _, script, _ := remindFixture(t, nil)
	legacy := request(t)
	legacy.RequestID, legacy.Prompt = "legacy", "legacy"
	offerRun(t, e, legacy)
	offerRun(t, e, nameRequest(t, "lead", "lead"))
	print := nameRequest(t, "print", "print")
	print.Unattended = true
	offerRun(t, e, print)
	spawn := nameRequest(t, "spawn", "spawn")
	spawn.MaxTasks, spawn.MaxTurns = 1, 8
	if res := nameResult(t, e, offerRun(t, e, spawn)); res.IsError {
		t.Fatalf("helper not started: %+v", res)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	select {
	case <-script.helper:
	case <-ctx.Done():
		t.Fatal("helper never ran")
	}
	storeless := &remindScript{offered: map[string]bool{}, helper: make(chan struct{})}
	offerRun(t, budgetEngine(t, storeless.backend()), nameRequest(t, "storeless", "storeless"))
	script.mu.Lock()
	defer script.mu.Unlock()
	if script.offered["legacy"] || !script.offered["lead"] || !script.offered["print"] || !script.offered["spawn"] {
		t.Fatalf("offers = %v", script.offered)
	}
	if offered, ran := script.offered["helper work"]; !ran || offered {
		t.Fatalf("helper offers = %v", script.offered)
	}
	if offered, ran := storeless.offered["storeless"]; !ran || offered {
		t.Fatalf("offered without a store: %v", storeless.offered)
	}
}
