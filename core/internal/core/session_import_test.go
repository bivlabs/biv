package core_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

const carriedExport = `{"sequence":1,"run_id":"SRC","kind":"state","time":"2026-11-20T00:00:00Z","run":{"id":"SRC","session_id":"SRC"}}
{"sequence":2,"run_id":"SRC","kind":"message","time":"2026-11-20T00:00:01Z","message":{"role":"user","content":"carried question"}}
{"sequence":3,"run_id":"SRC","kind":"message","time":"2026-11-20T00:00:02Z","message":{"role":"assistant","content":"carried answer"}}
`

func TestImportedSessionContinuesAndForksOnTheCallersBoundAccount(t *testing.T) {
	seen := make(chan []provider.Message, 4)
	adapter := backend{func(_ context.Context, input provider.Input) (provider.Turn, error) {
		seen <- input.Messages
		return provider.Turn{Text: "continued"}, nil
	}}
	engine, _, _ := boundEngine(t, adapter)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	base := request(t)
	root, err := engine.ImportSession(ctx, core.SessionImportRequest{RequestID: "import-once",
		Workspace: base.Workspace, File: "carried.jsonl", Data: []byte(carriedExport)})
	if err != nil || root.Request.Import == nil || root.State != core.Completed || root.Request.AuthBindingID != "" {
		t.Fatalf("import root = %+v, %v", root, err)
	}
	carried := func(label string) {
		t.Helper()
		var messages []provider.Message
		select {
		case messages = <-seen:
		case <-ctx.Done():
			t.Fatalf("%s never reached the model", label)
		}
		contents := make([]string, 0, len(messages))
		for _, message := range messages {
			contents = append(contents, message.Content)
		}
		at := slices.Index(contents, "carried question")
		if at < 0 || at+1 >= len(contents) || contents[at+1] != "carried answer" {
			t.Fatalf("%s did not carry the imported conversation: %q", label, contents)
		}
	}

	next := base
	next.RequestID, next.SessionID, next.Prompt = "after-import", root.SessionID, "continue please"
	run, err := engine.Submit(ctx, next)
	if err != nil || run.Request.AuthBindingID == "" || run.SessionIndex != 2 {
		t.Fatalf("continuation of an import = %+v, %v", run, err)
	}
	if run = terminalWithin(t, engine, run.ID, 5*time.Second); run.State != core.Completed {
		t.Fatalf("continuation ended %s: %s", run.State, run.Error)
	}
	carried("the continuation")

	branch := base
	branch.RequestID, branch.Prompt = "fork-import", "branch please"
	branch.Fork = &core.ForkReference{RunID: root.ID, Sequence: root.Sequence}
	forked, err := engine.Submit(ctx, branch)
	if err != nil || forked.Request.AuthBindingID == "" {
		t.Fatalf("fork at the import root = %+v, %v", forked, err)
	}
	if forked = terminalWithin(t, engine, forked.ID, 5*time.Second); forked.State != core.Completed {
		t.Fatalf("fork ended %s: %s", forked.State, forked.Error)
	}
	carried("the fork")
}
