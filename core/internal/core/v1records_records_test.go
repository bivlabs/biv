package core_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/drafts"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/provider"
)

type v1RecordsOthers struct {
	Goals    []v1RecordsGoal   `json:"goals"`
	Queues   []v1RecordsQueue  `json:"queues"`
	Inbox    any               `json:"proposal_inbox"`
	Editors  []v1RecordsEditor `json:"editors"`
	Tokens   []string          `json:"delivered_tokens"`
	Policies []string          `json:"policies"`
}

type v1RecordsGoal struct {
	State   core.GoalState `json:"state"`
	Control uint64         `json:"control_revision"`
	Kinds   []string       `json:"kinds"`
}

type v1RecordsQueue struct {
	Items []string `json:"items"`
	Kinds []string `json:"kinds"`
}

type v1RecordsEditor struct {
	ID      string `json:"id"`
	Process string `json:"process_state"`
	Text    string `json:"text"`
}

func v1RecordsReadOthers(t *testing.T, engine *core.Engine, dir string, runs []v1RecordsRun) v1RecordsOthers {
	t.Helper()
	var o v1RecordsOthers
	goals, err := filepath.Glob(filepath.Join(dir, "goals", "*.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range goals {
		id := filepath.Base(path[:len(path)-len(".jsonl")])
		goal, err := engine.Goal(t.Context(), id)
		if err != nil {
			t.Fatalf("goal %s: %v", id, err)
		}
		events, _, err := engine.GoalEvents(t.Context(), id, 0)
		if err != nil {
			t.Fatal(err)
		}
		g := v1RecordsGoal{State: goal.State, Control: goal.ControlRevision}
		for _, e := range events {
			g.Kinds = append(g.Kinds, e.Kind)
		}
		o.Goals = append(o.Goals, g)
	}
	seen := map[core.SessionID]bool{}
	for _, r := range runs {
		if seen[r.Session] || r.Session == "" {
			continue
		}
		seen[r.Session] = true
		key := core.QueueKey{Workspace: v1RecordsWorkspace, SessionID: r.Session}
		if view, events, _, err := engine.Queue(key, 0); err == nil && len(events) != 0 {
			q := v1RecordsQueue{}
			for _, item := range view.Items {
				q.Items = append(q.Items, item.ID+":"+item.State)
			}
			for _, e := range events {
				q.Kinds = append(q.Kinds, e.Kind)
			}
			o.Queues = append(o.Queues, q)
		}
		editors, err := engine.Editors(drafts.Key{Workspace: v1RecordsWorkspace, SessionID: string(r.Session)})
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range editors {
			full, err := engine.Editor(e.ID)
			if err != nil {
				t.Fatal(err)
			}
			ed := v1RecordsEditor{ID: e.ID}
			if full.Process != nil {
				ed.Process = string(full.Process.State)
			}
			if full.Text != nil {
				ed.Text = *full.Text
			}
			o.Editors = append(o.Editors, ed)
		}
	}
	if o.Inbox, err = engine.ProposalInbox(t.Context(), v1RecordsWorkspace); err != nil {
		t.Fatal(err)
	}
	o.Tokens = core.V1RecordsDeliveredTokensForTest(dir)
	artifacts, err := engine.Policies.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range artifacts {
		o.Policies = append(o.Policies, a.SHA256)
	}
	slices.Sort(o.Policies)
	return o
}

func v1RecordsWriteOthers(t *testing.T, engine *core.Engine, dir string, loop core.Run, submit func(string, func(*core.Request)) core.Run) {
	t.Helper()
	ws := v1RecordsWorkspace
	key := core.QueueKey{Workspace: ws, SessionID: loop.SessionID}
	view := queueView(t, engine, key)
	queued := loop.Request
	queued.RequestID, queued.SessionID, queued.Prompt = "v1-queued", loop.SessionID, "v1 queued"
	if _, err := engine.ChangeQueue(t.Context(), core.QueueChange{QueueKey: key, RequestID: "v1-enqueue",
		ExpectedRevision: view.Revision, Action: "add", AfterRunID: loop.ID, Request: &queued}); err != nil {
		t.Fatal(err)
	}
	waitQueue(t, engine, key, func(v core.QueueView) bool { return queueItemState(v, "v1-queued") == "completed" })
	draft := drafts.Key{Workspace: ws, SessionID: string(loop.SessionID)}
	if _, err := engine.Drafts.Put(t.Context(), drafts.Change{Key: draft, RequestID: "v1-draft", Text: "before"}); err != nil {
		t.Fatal(err)
	}
	editor, err := engine.StartEditor(t.Context(), core.EditorRequest{Key: draft, RequestID: "v1-editor", ExpectedRevision: 1,
		Argv: []string{"/bin/sh", "-c", `printf 'edited' > "$1"`, "editor"}, Cols: 80, Rows: 24, Timeout: 10})
	if err != nil {
		t.Fatal(err)
	}
	finishedEditor(t, engine, editor)
	v1RecordsWriteProposal(t, engine, submit)
	if err := core.RecordDeliveredTokens(dir, filepath.Join(filepath.Dir(ws), "client.json")); err != nil {
		t.Fatal(err)
	}
	policy := filepath.Join(filepath.Dir(ws), "policy")
	if err := os.WriteFile(policy, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Policies.Install(policy); err != nil {
		t.Fatal(err)
	}
}

func v1RecordsWriteProposal(t *testing.T, engine *core.Engine, submit func(string, func(*core.Request)) core.Run) {
	t.Helper()
	record, err := engine.Intents.Apply(t.Context(), intents.Change{ID: "v1-intent", Workspace: v1RecordsWorkspace, RequestID: "v1-intent",
		Document: json.RawMessage(`{"version":1,"original":{"text":"Keep this task bounded"},"caller":{"kind":"human"}}`)})
	if err != nil {
		t.Fatal(err)
	}
	pin := record.Reference()
	run := completed(t, engine, submit("v1 proposing", func(r *core.Request) { r.Intent = &pin }).ID)
	_, events, _, err := engine.Snapshot(run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if event.Message == nil || event.Message.Role != provider.Assistant {
			continue
		}
		data, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := engine.RecordProposals(t.Context(), run.ID, core.ProposalReport{RequestID: "v1-report", Intent: pin,
			SourceSequence: event.Sequence, SourceSHA256: fmt.Sprintf("%x", sha256.Sum256(data)),
			Items: []core.Proposal{{ID: "later", Title: "A separate improvement", Detail: "Tidy the notes.", Rationale: "It is outside the current task."}}}); err != nil {
			t.Fatal(err)
		}
		inbox, err := engine.ProposalInbox(t.Context(), v1RecordsWorkspace)
		if err != nil || len(inbox.Entries) == 0 {
			t.Fatalf("no proposal in the inbox: %v", err)
		}
		if _, err := engine.ChangeProposalState(t.Context(), core.ProposalStateChange{Workspace: v1RecordsWorkspace,
			Key: inbox.Entries[0].Key, From: core.ProposalRecorded, To: core.ProposalChosen, RequestID: "v1-choose"}); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Fatal("the proposing run has no assistant message")
}
