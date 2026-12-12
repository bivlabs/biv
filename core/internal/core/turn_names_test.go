package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func nameSaveCall(t *testing.T, id, name, at string) provider.ToolCall {
	t.Helper()
	args := map[string]string{"name": name}
	if at != "" {
		args["at"] = at
	}
	data, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return provider.ToolCall{ID: id, Name: "name_save_point", Arguments: data}
}

func nameSaveList() provider.ToolCall {
	return provider.ToolCall{ID: "names", Name: "list_changes", Arguments: json.RawMessage(`{"names":true}`)}
}

type nameSaveRow struct {
	Name   string     `json:"name"`
	TurnID core.RunID `json:"turn_id"`
	Time   time.Time  `json:"time"`
	At     string     `json:"at"`
	Here   bool       `json:"here"`
}

func nameSaveRows(t *testing.T, e *core.Engine, run core.Run, id string) []nameSaveRow {
	t.Helper()
	var rows []nameSaveRow
	if err := json.Unmarshal([]byte(changeResult(t, e, run, id, false)), &rows); err != nil {
		t.Fatal(err)
	}
	return rows
}

func nameSavePoints(t *testing.T, e *core.Engine, run core.Run) []core.SavePoint {
	t.Helper()
	var points []core.SavePoint
	for _, ev := range runEvents(t, e, run.ID) {
		if ev.Kind == "save_point_named" {
			points = append(points, *ev.SavePoint)
		}
	}
	return points
}

func TestNameSavePointMarksTheChosenStateAndLists(t *testing.T) {
	keepTestHome(t)
	cfg := changePorts()
	cfg.TurnStart = func(_ context.Context, run core.Run) (core.SavePoint, error) {
		branch := "main"
		if run.Request.RequestID == "turn-4" {
			branch = "other"
		}
		return core.SavePoint{Root: run.Request.Workspace, Branch: branch, Head: "start-" + run.Request.RequestID}, nil
	}
	e, submit := changeThread(t, cfg)
	r := request(t)
	r.Loop.Version = 1
	first := submit(r, nameSaveCall(t, "default", "  before   the Redesign ", ""), nameSaveCall(t, "after", "v1", "after_this_request"))
	r.SessionID = first.SessionID
	second := submit(r, nameSaveCall(t, "before", "리디자인 전", "before_this_request"))
	listed := submit(r, nameSaveList())
	moved := submit(r, nameSaveList())

	for _, tc := range []struct {
		id   string
		want nameSaveRow
	}{
		{"default", nameSaveRow{"before the Redesign", first.ID, time.Time{}, "before_this_request", true}},
		{"after", nameSaveRow{"v1", first.ID, time.Time{}, "after_this_request", true}},
	} {
		var got nameSaveRow
		if err := json.Unmarshal([]byte(changeResult(t, e, first, tc.id, false)), &got); err != nil || got != tc.want {
			t.Fatalf("%s: got %+v, want %+v (%v)", tc.id, got, tc.want, err)
		}
	}
	points := nameSavePoints(t, e, first)
	if len(points) != 2 || points[0].Name != "before the Redesign" || points[0].At != "before_this_request" ||
		points[1].Name != "v1" || points[1].At != "after_this_request" || points[0].Head != "start-turn-1" || points[1].Head != "start-turn-1" {
		t.Fatalf("recorded points %+v", points)
	}
	if points := nameSavePoints(t, e, second); len(points) != 1 || points[0].At != "before_this_request" {
		t.Fatalf("second turn points %+v", points)
	}
	rows := nameSaveRows(t, e, listed, "names")
	want := []nameSaveRow{{"리디자인 전", second.ID, time.Time{}, "before_this_request", true},
		{"v1", first.ID, time.Time{}, "after_this_request", true}, {"before the Redesign", first.ID, time.Time{}, "before_this_request", true}}
	if len(rows) != len(want) {
		t.Fatalf("listed %+v", rows)
	}
	for i, row := range rows {
		at := row.Time
		row.Time = time.Time{}
		if at.IsZero() || row != want[i] {
			t.Fatalf("row %d: got %+v at %v, want %+v", i, row, at, want[i])
		}
	}
	for _, row := range nameSaveRows(t, e, moved, "names") {
		if row.Here {
			t.Fatalf("%q listed as on the current branch after the branch changed", row.Name)
		}
	}
}

func TestNameSavePointRefusesTakenAndInvalidNames(t *testing.T) {
	keepTestHome(t)
	e, submit := changeThread(t, changePorts())
	r := request(t)
	r.Loop.Version = 1
	first := submit(r, nameSaveCall(t, "name", "Before the redesign", ""),
		nameSaveCall(t, "same-turn", "BEFORE THE REDESIGN", "after_this_request"))
	r.SessionID = first.SessionID
	later := submit(r, nameSaveCall(t, "spacing", " before  the\u00a0redesign ", ""), nameSaveCall(t, "empty", "   ", ""),
		nameSaveCall(t, "long", strings.Repeat("가", 61), ""), nameSaveCall(t, "control", "before\nthe", ""),
		nameSaveCall(t, "at", "fine", "later"), nameSaveCall(t, "max", strings.Repeat("가", 60), ""))
	other := r
	other.SessionID = ""
	elsewhere := submit(other, nameSaveCall(t, "elsewhere", "Before the redesign", ""))

	changeResult(t, e, first, "name", false)
	changeResult(t, e, first, "same-turn", true)
	for _, id := range []string{"spacing", "empty", "long", "control", "at"} {
		changeResult(t, e, later, id, true)
	}
	changeResult(t, e, later, "max", false)
	changeResult(t, e, elsewhere, "elsewhere", false)
	for _, tc := range []struct {
		run  core.Run
		want int
	}{{first, 1}, {later, 1}, {elsewhere, 1}} {
		if got := len(nameSavePoints(t, e, tc.run)); got != tc.want {
			t.Fatalf("%s: %d recorded names, want %d", tc.run.ID, got, tc.want)
		}
	}
}

func TestNameSavePointNeedsASavePoint(t *testing.T) {
	keepTestHome(t)
	cfg := changePorts()
	cfg.TurnStart = func(context.Context, core.Run) (core.SavePoint, error) {
		return core.SavePoint{}, errors.New("no repository")
	}
	e, submit := changeThread(t, cfg)
	r := request(t)
	r.Loop.Version = 1
	run := submit(r, nameSaveCall(t, "name", "v1", ""), nameSaveList())
	changeResult(t, e, run, "name", true)
	if rows, points := nameSaveRows(t, e, run, "names"), nameSavePoints(t, e, run); rows == nil || len(rows) != 0 || len(points) != 0 {
		t.Fatalf("rows %+v, points %+v", rows, points)
	}
}

func TestSavePointNamesSurviveReopen(t *testing.T) {
	keepTestHome(t)
	dir := t.TempDir()
	var calls []provider.ToolCall
	b := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if len(calls) != 0 && in.Messages[len(in.Messages)-1].Role == provider.User {
			return provider.Turn{ToolCalls: calls}, nil
		}
		return provider.Turn{Text: "done"}, nil
	}}
	open := func() *core.Engine {
		t.Helper()
		cfg := changePorts()
		cfg.Directory, cfg.Credentials = dir, credentials{}
		cfg.Backends = map[provider.Name]provider.Backend{provider.OpenAI: b}
		e, err := newTestEngine(t, t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	r := request(t)
	r.Loop.Version, r.RequestID = 1, "name"
	e := open()
	calls = []provider.ToolCall{nameSaveCall(t, "name", "before the redesign", "")}
	first := offerRun(t, e, r)
	changeResult(t, e, first, "name", false)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := open()
	t.Cleanup(func() {
		if err := reopened.Close(); err != nil {
			t.Error(err)
		}
	})
	r.SessionID, r.RequestID = first.SessionID, "list"
	calls = []provider.ToolCall{nameSaveList(), nameSaveCall(t, "again", "Before The Redesign", "")}
	second := offerRun(t, reopened, r)
	if second.State != core.Completed {
		t.Fatalf("%s: %s", second.State, second.Error)
	}
	rows := nameSaveRows(t, reopened, second, "names")
	if len(rows) != 1 || rows[0].Name != "before the redesign" || rows[0].TurnID != first.ID || !rows[0].Here {
		t.Fatalf("after reopen: %+v", rows)
	}
	changeResult(t, reopened, second, "again", true)
}
