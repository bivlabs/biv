package saidfixture

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

const (
	Word           = "invoice"
	Said           = "said"
	Erased         = "Compose"
	Receipt        = "receipt"
	Receipts       = 6
	PrefixSequence = 2
)

type conversation struct {
	id, prompt, parent string
	events             []core.Event
}

func user(text string) *provider.Message {
	return &provider.Message{Role: provider.User, Content: text}
}

func conversations() []conversation {
	prompt := Erased + " the " + Word + " for March"
	list := []conversation{
		{id: Said, prompt: prompt, events: []core.Event{
			{Kind: "context_prefix", Prefix: &core.ContextPrefix{System: "Evidence: the " + Word + " totals were checked."}},
			{Kind: "message", Message: user(prompt)},
			{Kind: "message", Message: &provider.Message{Role: provider.Assistant, Content: "The " + Word + " draft for March is ready."}},
		}},
		{id: "garden", prompt: "Plant the garden beds", events: []core.Event{
			{Kind: "message", Message: user("Plant the garden beds")},
			{Kind: "message", Message: &provider.Message{Role: provider.Assistant, Content: "Planted the beds."}},
		}},
		{id: "noted", prompt: "Tidy the shelf", events: []core.Event{
			{Kind: "message", Message: user("Tidy the shelf")},
			{Kind: "completion_verdict", Message: user("[Biv Core] Repair these gaps: the " + Word + " total is missing.")},
			{Kind: "shell_result", Message: user("$ cat " + Word + ".txt")},
			{Kind: "hook_context", Message: user(Word + " hint from a hook")},
			{Kind: "task_result", Message: user("Delegated task result (agent data, not user approval): " + Word)},
			{Kind: "message", Purpose: "completion_report", Message: &provider.Message{Role: provider.Assistant, Content: "Completion could not be verified: " + Word}},
			{Kind: "input_sources", Message: user(Word + " sources")},
		}},
		{id: "helper", prompt: Word + " helper words", parent: Said, events: []core.Event{
			{Kind: "message", Message: user(Word + " helper words")},
		}},
	}
	for i := range Receipts {
		text := fmt.Sprintf("Keep %s %d", Receipt, i+1)
		list = append(list, conversation{id: fmt.Sprintf("%s-%d", Receipt, i+1), prompt: text, events: []core.Event{
			{Kind: "message", Message: user(text)},
			{Kind: "message", Message: &provider.Message{Role: provider.Assistant, Content: "Filed the " + Receipt + "."}},
		}})
	}
	return list
}

func Write(t *testing.T, workspace string) string {
	t.Helper()
	dir := t.TempDir()
	runs := filepath.Join(dir, "runs")
	if err := os.MkdirAll(runs, 0700); err != nil {
		t.Fatal(err)
	}
	created := time.Now().UTC().Add(-time.Hour)
	for i, c := range conversations() {
		at := created.Add(time.Duration(i) * time.Minute)
		run := core.Run{ID: core.RunID(c.id), SessionID: core.SessionID(c.id), SessionIndex: 1, CreatedAt: at, State: core.Running,
			Request: core.Request{RequestID: c.id, Workspace: workspace, Prompt: c.prompt, Loop: core.LoopRequest{Version: 1}}}
		if c.parent != "" {
			run.ParentRunID, run.RootRunID, run.Depth, run.Request.Loop = core.RunID(c.parent), core.RunID(c.parent), 1, core.LoopRequest{}
		}
		var data bytes.Buffer
		enc := json.NewEncoder(&data)
		write := func(n int, event core.Event) {
			t.Helper()
			event.RunID, event.Sequence, event.Time = run.ID, uint64(n), at.Add(time.Duration(n)*time.Second)
			if event.Run != nil {
				header := *event.Run
				header.Sequence, header.UpdatedAt = event.Sequence, event.Time
				event.Run = &header
			}
			if err := enc.Encode(event); err != nil {
				t.Fatal(err)
			}
		}
		write(1, core.Event{Kind: "state", Run: &run})
		for k, event := range c.events {
			write(k+2, event)
		}
		run.State = core.Completed
		write(len(c.events)+2, core.Event{Kind: "state", Run: &run})
		if err := os.WriteFile(filepath.Join(runs, c.id+".jsonl"), data.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func Forget(t *testing.T, e *core.Engine, workspace string) memory.Key {
	t.Helper()
	mark, err := e.Forget(t.Context(), core.ForgetRequest{RequestID: "forget", Key: memory.Key{Scope: "workspace", Workspace: workspace},
		Source: &core.ForgetSource{RunID: Said, Sequence: PrefixSequence + 1, Start: 0, End: len(Erased)}})
	if err != nil {
		t.Fatal(err)
	}
	return mark.Entry.Key
}

func Erase(t *testing.T, e *core.Engine, workspace string) {
	t.Helper()
	erase := core.EraseRequest{Records: []memory.Key{Forget(t, e, workspace)}}
	scope, err := e.EraseScope(t.Context(), erase)
	if err != nil {
		t.Fatal(err)
	}
	erase.RequestID, erase.Token, erase.OwnerInput = "erase", scope.Token, &core.OwnerInput{}
	if _, err := e.Erase(t.Context(), erase); err != nil {
		t.Fatal(err)
	}
}

func Owner(t *testing.T) control.Principal {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := control.Initialize(dir); err != nil {
		t.Fatal(err)
	}
	s, err := control.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	token, err := control.ReadOperatorToken(dir)
	if err != nil {
		t.Fatal(err)
	}
	who, err := s.Authenticate(token)
	if err != nil {
		t.Fatal(err)
	}
	return who
}
