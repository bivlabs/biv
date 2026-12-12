package titlefixture

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

const (
	Workspace = "/work/titles"
	Erased    = "remembered"
)

type conversation struct {
	id, prompt, parent string
	loop               bool
}

var conversations = []conversation{
	{id: "loop", prompt: "\n  Plan the   garden beds\nwith details", loop: true},
	{id: "labelled", prompt: "Pick a colour", loop: true},
	{id: "cleared", prompt: "Clear the label", loop: true},
	{id: "plain", prompt: "Plain request"},
	{id: "helper", prompt: "Helper words", parent: "plain", loop: true},
	{id: "erased", prompt: Erased + " garden plan", loop: true},
}

func Write(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runs := filepath.Join(dir, "runs")
	if err := os.MkdirAll(runs, 0700); err != nil {
		t.Fatal(err)
	}
	created := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for i, c := range conversations {
		at := created.Add(time.Duration(i) * time.Minute)
		run := core.Run{ID: core.RunID(c.id), SessionID: core.SessionID(c.id), SessionIndex: 1, CreatedAt: at, State: core.Running,
			Request: core.Request{RequestID: c.id, Workspace: Workspace, Prompt: c.prompt}}
		if c.loop {
			run.Request.Loop = core.LoopRequest{Version: 1}
		}
		if c.parent != "" {
			run.ParentRunID, run.RootRunID, run.Depth = core.RunID(c.parent), core.RunID(c.parent), 1
		}
		var data bytes.Buffer
		enc := json.NewEncoder(&data)
		write := func(n uint64, event core.Event) {
			t.Helper()
			event.RunID, event.Sequence, event.Time = run.ID, n, at
			if event.Run != nil {
				header := *event.Run
				header.Sequence, header.UpdatedAt = n, at
				event.Run = &header
			}
			if err := enc.Encode(event); err != nil {
				t.Fatal(err)
			}
		}
		write(1, core.Event{Kind: "state", Run: &run})
		write(2, core.Event{Kind: "message", Message: &provider.Message{Role: provider.User, Content: c.prompt}})
		run.State = core.Completed
		write(3, core.Event{Kind: "state", Run: &run})
		if err := os.WriteFile(filepath.Join(runs, c.id+".jsonl"), data.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func Label(t *testing.T, e *core.Engine) {
	t.Helper()
	change := func(session, request, label string, revision uint64) uint64 {
		t.Helper()
		event, err := e.ChangeSessionLabel(t.Context(), core.SessionLabelChange{Workspace: Workspace, SessionID: core.SessionID(session),
			RequestID: request, ExpectedRevision: revision, Label: label})
		if err != nil {
			t.Fatal(err)
		}
		return event.Sequence
	}
	change("labelled", "label-kept", "Kept label", 0)
	change("cleared", "label-cleared", "", change("cleared", "label-set", "Temporary label", 0))
}

func Erase(t *testing.T, e *core.Engine) {
	t.Helper()
	mark, err := e.Forget(t.Context(), core.ForgetRequest{RequestID: "forget", Key: memory.Key{Scope: "workspace", Workspace: Workspace},
		Source: &core.ForgetSource{RunID: "erased", Sequence: 2, Start: 0, End: len(Erased)}})
	if err != nil {
		t.Fatal(err)
	}
	erase := core.EraseRequest{Records: []memory.Key{mark.Entry.Key}}
	scope, err := e.EraseScope(t.Context(), erase)
	if err != nil {
		t.Fatal(err)
	}
	erase.RequestID, erase.Token, erase.OwnerInput = "erase", scope.Token, &core.OwnerInput{}
	if _, err := e.Erase(t.Context(), erase); err != nil {
		t.Fatal(err)
	}
}
