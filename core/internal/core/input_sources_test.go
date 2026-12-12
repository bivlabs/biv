package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

type inputFixture struct {
	*testing.T
	*Engine
	dir string
}

func inputJournals(t *testing.T) inputFixture {
	t.Helper()
	dir := t.TempDir()
	m, err := memory.OpenSQL(t.Context(), storagecheck.ProfileDB(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	return inputFixture{t, &Engine{runs: map[RunID]*activeRun{}, Memory: m}, dir}
}

func (f inputFixture) run(r Run) runTools {
	f.Helper()
	if r.Request.Workspace == "" {
		r.Request.Workspace = f.dir
	}
	if r.Request.RequestID == "" {
		r.Request.RequestID = string(r.ID)
	}
	if r.SessionID == "" {
		r.SessionID = SessionID(r.ID)
	}
	if r.SessionIndex == 0 {
		r.SessionIndex = 1
	}
	if r.State == "" {
		r.State = Running
	}
	j, err := openJournal(filepath.Join(f.dir, string(r.ID)+".jsonl"))
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() {
		if err := j.close(); err != nil {
			f.Error(err)
		}
	})
	f.runs[r.ID] = &activeRun{journal: j}
	f.event(r.ID, Event{Kind: "state", Run: &r})
	return runTools{f.Engine, r}
}

func (f inputFixture) event(id RunID, ev Event) inputRef {
	f.Helper()
	j := f.runs[id].journal
	j.mu.Lock()
	defer j.mu.Unlock()
	rec, err := j.appendLocked(ev)
	if err != nil {
		f.Fatal(err)
	}
	return inputRef{id, rec.Sequence, fmt.Sprintf("%x", sha256.Sum256(rec.raw))}
}

func (f inputFixture) prompt(r runTools) inputRef {
	return f.event(r.run.ID, Event{Kind: "message", Message: &provider.Message{Role: provider.User, Content: r.run.Request.Prompt}, Owner: ownerMark(r.run.Request.Prompt, r.run.Request.OwnerInput)})
}

func (f inputFixture) read(r runTools, ref inputRef, fields map[string]int) (string, error) {
	f.Helper()
	args := map[string]any{"run_id": ref.RunID, "sequence": ref.Sequence, "sha256": ref.SHA256}
	for k, v := range fields {
		args[k] = v
	}
	raw, err := json.Marshal(args)
	if err != nil {
		f.Fatal(err)
	}
	return r.readInput(f.Context(), provider.ToolCall{Name: "read_input", Arguments: raw})
}

func (f inputFixture) denied(r runTools, ref inputRef, why string) {
	f.Helper()
	if got, err := f.read(r, ref, nil); err == nil || got != "" {
		f.Fatalf("%s: forbidden input returned: %s", why, got)
	}
}

func (f inputFixture) catalog(r runTools) (string, struct {
	Sources []inputExcerpt
	Latest  inputRef `json:"latest_correction"`
	Omitted int
}) {
	f.Helper()
	var out struct {
		Sources []inputExcerpt
		Latest  inputRef `json:"latest_correction"`
		Omitted int
	}
	const prefix = "unchanged explicit intent"
	system, err := f.projectInputs(f.Context(), r.run, prefix)
	if err != nil || !strings.HasPrefix(system, prefix) {
		f.Fatalf("lost existing prefix: %v", err)
	}
	if err := json.Unmarshal([]byte(system[strings.LastIndex(system, "\n")+1:]), &out); err != nil {
		f.Fatal(err)
	}
	return system, out
}

func TestInputSourcesExactBytePagesAndNoReplay(t *testing.T) {
	f := inputJournals(t)
	text := strings.Repeat("x", 65535) + "한" + strings.Repeat("y", (1<<20)-65538)
	r := f.run(Run{ID: "large", Request: Request{Prompt: text, OwnerInput: &OwnerInput{}}})
	ref := f.prompt(r)
	target := filepath.Join(f.dir, "not-created")
	command := f.event(r.run.ID, Event{Kind: "tool_started", ToolCall: &provider.ToolCall{ID: "orphan", Name: "write_file", Arguments: json.RawMessage(`{"path":"not-created","content":"forbidden"}`)}})
	f.denied(r, command, "effect is not input")
	system, catalog := f.catalog(r)
	if len(system) > 16<<10 || len(catalog.Sources) != 1 || catalog.Sources[0].Ref != ref || !catalog.Sources[0].Incomplete || catalog.Sources[0].Size != len(text) {
		t.Fatal("large request catalog unbounded or lost the full reference")
	}
	var rebuilt strings.Builder
	for offset := 0; offset <= len(text); {
		data, err := f.read(r, ref, map[string]int{"offset_bytes": offset})
		if err != nil {
			t.Fatal(err)
		}
		var page struct {
			Ref        inputRef `json:"source_ref"`
			Size       int
			Offset     int    `json:"offset_bytes"`
			Next       int    `json:"next_offset_bytes"`
			Data       []byte `json:"data_base64"`
			Text       *string
			EOF        bool
			Provenance string
		}
		if err := json.Unmarshal([]byte(data), &page); err != nil {
			t.Fatal(err)
		}
		end := min(offset+65536, len(text))
		if page.Ref != ref || page.Size != len(text) || page.Offset != offset || page.Next != end || string(page.Data) != text[offset:end] || page.EOF != (end == len(text)) ||
			(page.Text != nil) != utf8.Valid(page.Data) || page.Text != nil && *page.Text != string(page.Data) || page.Provenance != "owner" {
			t.Fatalf("wrong byte page at %d", offset)
		}
		rebuilt.Write(page.Data)
		if offset == len(text) {
			break
		}
		offset = page.Next
	}
	if rebuilt.String() != text {
		t.Fatal("full prompt changed")
	}
	for _, fields := range []map[string]int{{"offset_bytes": -1}, {"offset_bytes": len(text) + 1}, {"limit_bytes": 0}, {"limit_bytes": 65537}} {
		if data, err := f.read(r, ref, fields); err == nil || data != "" {
			t.Fatalf("invalid page accepted: %v", fields)
		}
	}
	bad := ref
	bad.SHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
	f.denied(r, bad, "text hash is not event identity")
	state, _ := f.runs[r.run.ID].journal.state()
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) || state.Sequence != command.Sequence {
		t.Fatal("reading input replayed a file or journal effect")
	}
}

func TestInputSourcesCorrectionsAndPrivacy(t *testing.T) {
	f := inputJournals(t)
	r := f.run(Run{ID: "current", Request: Request{Prompt: "original"}})
	first := f.prompt(r)
	var latest, applied inputRef
	for i := range 18 {
		ins := Instruction{RequestID: fmt.Sprintf("steer-%d", i), Text: fmt.Sprintf("exact correction %d\n", i), OwnerInput: &OwnerInput{}}
		ev := Event{Kind: "instruction_queued", Instruction: &ins, Owner: &OwnerMark{}}
		latest = f.event(r.run.ID, ev)
		f.denied(r, latest, "pending steering not applied")
		ev.Kind = "instruction_applied"
		ev.Message = &provider.Message{Role: provider.User, Content: ins.Text}
		applied = f.event(r.run.ID, ev)
	}
	for i := range 6 {
		id := fmt.Sprintf("agent-%d", i)
		ins := &Instruction{RequestID: id, Text: "from another agent"}
		ev := Event{Kind: "instruction_queued", Instruction: ins, TaskMessage: &TaskMessage{RequestID: id, From: "child", To: r.run.ID, Text: ins.Text}}
		f.event(r.run.ID, ev)
		ev.Kind, ev.TaskMessage = "instruction_applied", nil
		agent := f.event(r.run.ID, ev)
		got, err := f.read(r, agent, nil)
		if err != nil || !strings.Contains(got, `"provenance":"agent"`) || !strings.Contains(got, `"from_run_id":"child"`) {
			t.Fatal("lost agent provenance on applied alias", err)
		}
	}
	system, c := f.catalog(r)
	if c.Latest != latest || c.Sources[0].Ref != first || c.Omitted == 0 || !strings.Contains(system, `exact correction 17\n`) {
		t.Fatal("recent agent messages displaced latest correction or original")
	}
	if _, err := f.Forget(t.Context(), ForgetRequest{Key: memory.Key{Scope: "workspace", Workspace: f.dir}, RequestID: "forget-applied", Source: &ForgetSource{RunID: r.run.ID, Sequence: applied.Sequence}}); err != nil {
		t.Fatal(err)
	}
	f.denied(r, latest, "forgotten applied alias")
	f.denied(r, applied, "forgotten source")
	ins := &Instruction{RequestID: "masked", Text: "masked original"}
	q := f.event(r.run.ID, Event{Kind: "instruction_queued", Instruction: ins})
	red := f.event(r.run.ID, Event{Kind: "instruction_applied", Instruction: ins, Redaction: &EventRedaction{SHA256: strings.Repeat("0", 64)}})
	f.denied(r, red, "redacted original")
	f.denied(r, q, "redacted alias")
	system, _ = f.catalog(r)
	if strings.Contains(system, `exact correction 17\n`) || strings.Contains(system, "masked original") {
		t.Fatal("private correction in catalog")
	}
	f.recovery.runs = map[RunID]bool{r.run.ID: true}
	f.denied(r, first, "quarantined current run")
}

func TestInputSourcesFrozenHistoryAcrossRouteAndCheckpoint(t *testing.T) {
	f := inputJournals(t)
	old := f.run(Run{ID: "old", Request: Request{Prompt: strings.Repeat("h", 70<<10), Model: "first"}})
	orig := f.prompt(old)
	check := f.event(old.run.ID, Event{Kind: "context_checkpoint", Checkpoint: &ContextCheckpoint{Messages: []provider.Message{{Role: provider.User, Content: "synthetic summary"}}}})
	next := f.run(Run{ID: "branch", Request: Request{Prompt: "new objective", AllowRouteChange: true, Model: "second", Fork: &ForkReference{RunID: old.run.ID, Sequence: check.Sequence}}})
	current := f.prompt(next)
	post := f.event(old.run.ID, Event{Kind: "instruction_queued", Instruction: &Instruction{RequestID: "future", Text: "future correction"}})
	for _, id := range []RunID{"unrelated", "foreign"} {
		req := Request{Prompt: string(id)}
		if id == "foreign" {
			req.Workspace = t.TempDir()
		}
		f.denied(next, f.prompt(f.run(Run{ID: id, Request: req})), "unrelated workspace or session")
	}
	f.denied(next, check, "checkpoint is not original")
	f.denied(next, post, "future fork tail")
	got, err := f.read(next, orig, map[string]int{"offset_bytes": 70<<10 - 4, "limit_bytes": 4})
	if err != nil || !strings.Contains(got, `"text":"hhhh"`) {
		t.Fatal("admitted route-history bytes lost", err)
	}
	_, c := f.catalog(next)
	if len(c.Sources) != 2 || c.Sources[0].Kind != "history" || c.Sources[0].Ref != orig || c.Sources[1].Ref != current || c.Sources[1].Kind != "current_request" {
		t.Fatal("old input treated as current assignment or future source admitted")
	}
}

func TestInputSourcesChildAdmissionAndOrigin(t *testing.T) {
	for _, kind := range []string{"task_spawned", "team_created", "graph_submitted"} {
		t.Run(kind, func(t *testing.T) {
			f := inputJournals(t)
			prev := f.run(Run{ID: "earlier", State: Completed, Request: Request{Prompt: "private earlier request"}})
			private := f.prompt(prev)
			parent := f.run(Run{ID: "parent", SessionID: prev.run.SessionID, SessionIndex: 2, Request: Request{Prompt: "actual parent request", OwnerInput: &OwnerInput{}}})
			child := f.run(Run{ID: "child", ParentRunID: parent.run.ID, Depth: 1, Request: Request{Prompt: "assigned prompt", OwnerInput: &OwnerInput{}}})
			own := f.prompt(child)
			ref := f.prompt(parent)
			f.denied(child, ref, "child link without admission cutoff")
			admit := Event{Kind: kind}
			switch kind {
			case "task_spawned":
				admit.TaskResult = &TaskResult{Run: child.run}
			case "team_created":
				admit.Team = &TeamReceipt{ParentRunID: parent.run.ID, State: "accepted", Members: []Run{child.run}}
			case "graph_submitted":
				admit.Graph = &GraphView{ParentRunID: parent.run.ID, Nodes: []GraphNodeView{{RunID: child.run.ID}}}
			}
			f.event(parent.run.ID, admit)
			late := f.prompt(parent)
			f.denied(child, late, "parent input committed after admission")
			f.denied(child, private, "earlier parent session")
			steer := f.event(parent.run.ID, Event{Kind: "instruction_queued", Instruction: &Instruction{RequestID: "parent-only", Text: "unassigned"}})
			f.denied(child, steer, "parent steering")
			_, c := f.catalog(child)
			if len(c.Sources) != 2 || c.Sources[0].Ref != ref || c.Sources[0].Kind != "parent_original" || c.Sources[0].Provenance != "owner" ||
				c.Sources[1].Ref != own || c.Sources[1].Provenance != "agent" || c.Sources[1].From != parent.run.ID {
				t.Fatal("child sources lost authority or expanded beyond assignment")
			}
			data, err := f.read(child, ref, nil)
			if err != nil || !strings.Contains(data, `"text":"actual parent request"`) {
				t.Fatal("child cannot read pre-admission original", err)
			}
		})
	}
}

type inputCompactBackend struct{ graphJournalBackend }

func (*inputCompactBackend) Complete(context.Context, provider.Input, func(string) error) (provider.Turn, error) {
	return provider.Turn{Text: "Done."}, nil
}

func (*inputCompactBackend) Compact(context.Context, provider.Input) (provider.Compacted, error) {
	return provider.Compacted{Messages: []provider.Message{{Role: provider.User, Content: "Fixture summary, not original input."}}}, nil
}

func TestInputSourcesAfterEngineCompactionAndModelChange(t *testing.T) {
	b := new(inputCompactBackend)
	e, err := newTestEngine(t, t.Context(), Config{Directory: t.TempDir(), Credentials: b, Backends: map[provider.Name]provider.Backend{provider.OpenAI: b}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	submit := func(req Request) (Run, []Event) {
		t.Helper()
		req, err := ParseRequest(req)
		if err != nil {
			t.Fatal(err)
		}
		r, err := e.Submit(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		for {
			current, events, changed, err := e.Snapshot(r.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			if current.State != Running {
				if current.State != Completed {
					t.Fatalf("fixture run failed: %s", current.Error)
				}
				return current, events
			}
			select {
			case <-changed:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
	}
	req := Request{RequestID: "original", Provider: provider.OpenAI, Auth: provider.APIKey, Model: "first", Prompt: strings.Repeat("x", 70<<10) + "END", Mode: "plan", Workspace: t.TempDir(), MaxTurns: 2, MaxTokens: 64, Timeout: 10, ContextBytes: 1 << 20}
	before, records := submit(req)
	var ref inputRef
	for _, ev := range records {
		if ev.Kind == "message" && ev.Message != nil && ev.Message.Role == provider.User {
			ref = inputRef{ev.RunID, ev.Sequence, fmt.Sprintf("%x", sha256.Sum256(ev.raw))}
		}
	}
	req.RequestID, req.Model, req.Prompt, req.SessionID, req.AllowRouteChange, req.Compact = "continuation", "second", "different objective", before.SessionID, true, true
	after, events := submit(req)
	changed, compacted := false, false
	f := inputFixture{t, e, req.Workspace}
	runtime := runTools{e, after}
	for _, ev := range events {
		if ev.Kind == "context_route_changed" {
			changed = true
		}
		if ev.Kind == "context_compacted" && ev.Checkpoint != nil {
			compacted = true
			f.denied(runtime, inputRef{ev.RunID, ev.Sequence, fmt.Sprintf("%x", sha256.Sum256(ev.raw))}, "summary after actual compaction")
		}
	}
	if !changed || !compacted || ref.Sequence == 0 {
		t.Fatal("fixture did not commit route change, compaction and original")
	}
	data, err := f.read(runtime, ref, map[string]int{"offset_bytes": 70 << 10})
	if err != nil || !strings.Contains(data, `"text":"END"`) {
		t.Fatal("model change and compaction lost original input tail", err)
	}
}
