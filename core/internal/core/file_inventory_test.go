package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

type inventoryResult struct {
	Read         []string `json:"read"`
	Changed      []string `json:"changed"`
	ReadTotal    int      `json:"read_total"`
	ChangedTotal int      `json:"changed_total"`
}

func inventoryRead(id, path string) provider.ToolCall {
	return provider.ToolCall{ID: id, Name: "read_file", Arguments: json.RawMessage(`{"path":"` + path + `"}`)}
}

func inventoryList() provider.ToolCall {
	return provider.ToolCall{ID: "list", Name: "list_changes", Arguments: json.RawMessage(`{"files":true}`)}
}

func inventoryThread(t *testing.T) (*core.Engine, core.Request, func(core.Request, ...[]provider.ToolCall) core.Run) {
	t.Helper()
	var script [][]provider.ToolCall
	step := 0
	e := changeEngine(t, changePorts(), backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		var calls []provider.ToolCall
		if in.Messages[0].Content == "helper" {
			if in.Messages[len(in.Messages)-1].Role == provider.User {
				calls = []provider.ToolCall{inventoryRead("helper-read", "helper.txt")}
			}
		} else {
			if step < len(script) {
				calls = script[step]
			}
			step++
		}
		if len(calls) == 0 {
			return provider.Turn{Text: "done"}, nil
		}
		return provider.Turn{ToolCalls: calls}, nil
	}})
	r := request(t)
	r.AllowWrite, r.Loop.Version, r.Unattended = true, 1, true
	for name, content := range map[string]string{"a.txt": "a", "b.txt": "before", "c.txt": "c", "helper.txt": "h", "secret.txt": "s"} {
		if err := os.WriteFile(filepath.Join(r.Workspace, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	seq := 0
	return e, r, func(r core.Request, steps ...[]provider.ToolCall) core.Run {
		t.Helper()
		seq++
		script, step, r.RequestID = steps, 0, fmt.Sprintf("turn-%d", seq)
		run := offerRun(t, e, r)
		if run.State != core.Completed {
			t.Fatalf("%s: %s", run.State, run.Error)
		}
		return run
	}
}

func inventoryOf(t *testing.T, e *core.Engine, run core.Run) inventoryResult {
	t.Helper()
	var got inventoryResult
	if err := json.Unmarshal([]byte(changeResult(t, e, run, "list", false)), &got); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestChangesListFilesReadAndChanged(t *testing.T) {
	e, r, submit := inventoryThread(t)
	submit(r, []provider.ToolCall{inventoryRead("secret", "secret.txt")})
	spawn, err := json.Marshal(core.TaskRequest{RequestID: "helper", Prompt: "helper", Mode: "plan", MaxTurns: 2, MaxTokens: 64, Timeout: 5})
	if err != nil {
		t.Fatal(err)
	}
	delegating := r
	delegating.MaxTurns, delegating.MaxTasks, delegating.TaskTurns = 6, 1, 2
	first := submit(delegating, []provider.ToolCall{{ID: "spawn", Name: "task_spawn", Arguments: spawn}}, nil,
		[]provider.ToolCall{inventoryRead("read-c", "c.txt")})
	if children := slotChildren(e, first.ID); len(children) != 1 || children[0].State != core.Completed {
		t.Fatalf("helper: %+v", children)
	}
	r.SessionID = first.SessionID
	changing := submit(r, []provider.ToolCall{saveBrief(), inventoryRead("read-a", "a.txt"), saveWrite("write", "w.txt"),
		inventoryRead("again-a", "./a.txt"), inventoryRead("missing", "missing.txt"),
		{ID: "edit", Name: "edit_file", Arguments: json.RawMessage(`{"path":"b.txt","old":"before","new":"after"}`)}})
	changeResult(t, e, changing, "missing", true)
	got := inventoryOf(t, e, submit(r, []provider.ToolCall{inventoryRead("read-b", "b.txt"), inventoryList()}))
	if !slices.Equal(got.Read, []string{"helper.txt", "c.txt", "a.txt", "b.txt"}) || got.ReadTotal != 4 ||
		!slices.Equal(got.Changed, []string{"w.txt", "b.txt"}) || got.ChangedTotal != 2 {
		t.Fatalf("inventory: %+v", got)
	}
}

func TestChangesListFilesBound(t *testing.T) {
	e, r, submit := inventoryThread(t)
	const files = 201
	var calls []provider.ToolCall
	for i := range files {
		name := fmt.Sprintf("f%03d.txt", i)
		if err := os.WriteFile(filepath.Join(r.Workspace, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		calls = append(calls, inventoryRead(name, name))
	}
	got := inventoryOf(t, e, submit(r, append(calls, inventoryList())))
	if len(got.Read) != files-1 || got.ReadTotal != files || got.Read[0] != "f000.txt" ||
		got.Read[files-2] != "f199.txt" || len(got.Changed) != 0 || got.ChangedTotal != 0 {
		t.Fatalf("bound: %d listed, totals %d/%d", len(got.Read), got.ReadTotal, got.ChangedTotal)
	}
}
