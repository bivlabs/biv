package service_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	p "github.com/bivlabs/biv/core/protocol"
)

func legacyPrincipal(t *testing.T) (*control.Store, control.Principal) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "control")
	storagecheck.OK(t, control.Initialize(dir))
	store, err := control.Open(dir)
	storagecheck.OK(t, err)
	t.Cleanup(func() { storagecheck.OK(t, store.Close()) })
	token, err := control.ReadOperatorToken(dir)
	storagecheck.OK(t, err)
	who, err := store.Authenticate(token)
	storagecheck.OK(t, err)
	return store, who
}

func TestLegacyModeJournal(t *testing.T) {
	ctx := t.Context()
	dir, ws := t.TempDir(), t.TempDir()
	wsJSON, err := json.Marshal(ws)
	storagecheck.OK(t, err)
	files := map[string][]byte{}
	for _, name := range []string{"runs/plan", "runs/work", "runs/lead", "runs/worker", "goals/notes-goal"} {
		data, err := os.ReadFile(filepath.Join("testdata", "legacy-modes", name+".jsonl"))
		storagecheck.OK(t, err)
		data = bytes.ReplaceAll(data, []byte(`"@workspace@"`), wsJSON)
		files[name] = data
		path := filepath.Join(dir, name+".jsonl")
		storagecheck.OK(t, os.MkdirAll(filepath.Dir(path), 0700))
		storagecheck.OK(t, os.WriteFile(path, data, 0600))
	}
	e, err := activefixture.New(t, ctx, core.Config{Directory: dir})
	storagecheck.OK(t, err)
	t.Cleanup(func() { storagecheck.OK(t, e.Close()) })
	for id, mode := range map[core.RunID]string{"plan": "plan", "work": "work", "lead": "plan", "worker": "work"} {
		run, events, _, err := e.Snapshot(id, 0)
		storagecheck.OK(t, err)
		if run.State != core.Completed || run.Request.Mode != mode || run.Sequence != uint64(len(events)) {
			t.Fatalf("reopened %s: %+v", id, run)
		}
		switch id {
		case "plan":
			if _, err := core.ParseRequest(run.Request); !errors.Is(err, core.ErrInvalid) {
				t.Fatalf("fixture no longer distinguishes replay from admission: %v", err)
			}
		case "work":
			if run.Request.SourceRunID != "plan" || run.Request.SourceSequence != 4 {
				t.Fatal("lost the plan used as the source of work")
			}
		case "lead", "worker":
			if run.Request.Goal == nil || run.Request.Goal.ID != "notes-goal" || run.Request.Goal.OperationID != "coordinate" {
				t.Fatalf("%s lost goal lineage", id)
			}
			if id == "worker" && (run.ParentRunID != "lead" || run.TaskRequest == nil || run.TaskRequest.Mode != "work") {
				t.Fatal("lost the worker's parent or delegated mode")
			}
		}
		var replay bytes.Buffer
		for _, ev := range events {
			storagecheck.OK(t, json.NewEncoder(&replay).Encode(ev))
		}
		if !bytes.Equal(replay.Bytes(), files["runs/"+string(id)]) {
			t.Fatalf("replay changed the %s journal bytes", id)
		}
	}
	tree, err := e.Tasks("lead")
	storagecheck.OK(t, err)
	if u, err := core.TreeUsage(e, tree); err != nil || len(tree.Tasks) != 2 || u.HelperRuns != 0 || u.Total.Output.Reported+u.Total.Output.Unreported != 0 {
		t.Fatalf("old journals' usage: %+v %v", u, err)
	}
	goals, _, err := e.GoalEvents(ctx, "notes-goal", 0)
	storagecheck.OK(t, err)
	if len(goals) != 1 || goals[0].Goal == nil || goals[0].Goal.Spec.Template.Mode != "work" {
		t.Fatal("lost the goal's recorded request template")
	}
	raw, err := json.Marshal(goals[0])
	storagecheck.OK(t, err)
	if !bytes.Equal(append(raw, '\n'), files["goals/notes-goal"]) {
		t.Fatal("replay changed the goal journal bytes")
	}
	_, operator := legacyPrincipal(t)
	s := service.NewThreads(e, present.English)
	type projection struct {
		Thread   json.RawMessage `json:"thread"`
		Markdown string          `json:"markdown"`
	}
	var views []projection
	for _, thread := range []p.ThreadID{"notes", "team"} {
		cut, err := s.Cut(ctx, operator, thread)
		storagecheck.OK(t, err)
		view, err := s.Read(ctx, operator, p.ThreadReadParams{Thread: thread}, cut)
		storagecheck.OK(t, err)
		raw, err := json.Marshal(view)
		storagecheck.OK(t, err)
		var md bytes.Buffer
		export, err := service.PrepareExport(e, cut.Runs, core.SessionID(thread), "markdown", &md)
		storagecheck.OK(t, err)
		storagecheck.OK(t, export(ctx, ctx.Err))
		views = append(views, projection{bytes.ReplaceAll(raw, wsJSON, []byte(`"@workspace@"`)), strings.ReplaceAll(md.String(), ws, "@workspace@")})

		parts, err := s.Export(ctx, operator, cut)
		storagecheck.OK(t, err)
		if len(parts) != len(cut.Runs) {
			t.Fatalf("%s: %d JSONL parts for %d runs", thread, len(parts), len(cut.Runs))
		}
		for i, part := range parts {
			if part != string(files["runs/"+string(cut.Runs[i].ID)]) {
				t.Fatalf("%s: JSONL export changed run %s", thread, cut.Runs[i].ID)
			}
		}
	}
	storagecheck.Golden(t, views)
	for name, want := range files {
		data, err := os.ReadFile(filepath.Join(dir, name+".jsonl"))
		storagecheck.OK(t, err)
		if !bytes.Equal(data, want) {
			t.Fatalf("replaying or exporting rewrote %s", name)
		}
	}
}
