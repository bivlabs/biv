package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/agent/turnpolicy"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestLoopWorkspaceGate(t *testing.T) {
	call := func(id, name, args string) provider.ToolCall {
		return provider.ToolCall{ID: id, Name: name, Arguments: json.RawMessage(args)}
	}
	brief := func(id, kind string, n int, page string) provider.ToolCall {
		scale := ""
		if kind != "answer" {
			scale = `,"scale":"small_change"`
		}
		return call(id, "set_brief", fmt.Sprintf(`{"kind":%q%s,"goal":"update","for_whom":"owner","done_when":["visible"],"files_estimate":%d,"plan_page":%q}`, kind, scale, n, page))
	}
	write := func(id, path string) provider.ToolCall {
		return call(id, "write_file", fmt.Sprintf(`{"path":%q,"content":%q}`, path, id))
	}
	small := brief("brief", "change", 1, "")
	page := brief("planned", "change", 6, "Change the files and check the result.")
	investigate := call("inspect", "run_command", `{"argv":["/usr/bin/printf","observed"]}`)
	for _, tc := range []struct {
		name    string
		empty   bool
		calls   []provider.ToolCall
		refused map[string]string
		saved   map[string]string
		plans   []core.LoopPlan
	}{
		{name: "read without brief", calls: []provider.ToolCall{call("read", "read_file", `{"path":"seed"}`)}},
		{name: "answer", empty: true, calls: []provider.ToolCall{brief("brief", "answer", 0, ""), investigate, write("no", "a")},
			refused: map[string]string{"no": "investigation"}, plans: []core.LoopPlan{{Size: looprules.Small}}},
		{name: "plan only", calls: []provider.ToolCall{brief("brief", "plan_only", 1, ""), write("no", "a"), investigate},
			refused: map[string]string{"no": "investigation"}, plans: []core.LoopPlan{{Size: looprules.Small}}},
		{name: "small", calls: []provider.ToolCall{write("early", "forbidden"), small, write("applied", "a")},
			refused: map[string]string{"early": "set_brief"}, saved: map[string]string{"a": "applied"}, plans: []core.LoopPlan{{Size: looprules.Small}}},
		{name: "delegated write", calls: []provider.ToolCall{call("child", "task_spawn", `{"request_id":"child","prompt":"edit","allow_write":true,"max_turns":1}`)},
			refused: map[string]string{"child": "set_brief"}},
		{name: "default", calls: []provider.ToolCall{write("early", "forbidden"), investigate, write("retry", "a")},
			refused: map[string]string{"early": "set_brief", "inspect": "default brief"}, saved: map[string]string{"a": "retry"},
			plans: []core.LoopPlan{{Size: looprules.Medium, MinTodos: 2}}},
		{name: "large", calls: []provider.ToolCall{brief("brief", "change", 6, " "), write("early", "a"), investigate, page, write("applied", "a")},
			refused: map[string]string{"early": "plan_page", "inspect": "plan_page"}, saved: map[string]string{"a": "applied"},
			plans: []core.LoopPlan{{Size: looprules.Large, MinTodos: 2, NeedsPlanPage: true}, {Size: looprules.Large, MinTodos: 2, NeedsPlanPage: true}}},
		{name: "new project", empty: true, calls: []provider.ToolCall{confirmBriefCall(t, "unplanned", "page", "Build the page", looprules.Feature, "page"),
			write("early", "a"), studyBrief(t, looprules.Feature), write("applied", "a")},
			refused: map[string]string{"early": "plan_page"}, saved: map[string]string{"a": "applied"},
			plans: []core.LoopPlan{{Size: looprules.Large, MinTodos: 2, NeedsPlanPage: true}, {Size: looprules.Large, MinTodos: 2, NeedsPlanPage: true}}},
		{name: "observed growth", calls: []provider.ToolCall{small, write("a", "a"), write("again", "a"), write("failed", "seed/child"), write("b", "b"), write("c", "c"),
			write("notice", "forbidden"), write("d", "d"), write("e", "e"), write("f", "f"), write("blocked", "forbidden"), page, write("g", "g")},
			refused: map[string]string{"failed": "", "notice": "set_todo", "blocked": "plan_page"},
			saved:   map[string]string{"a": "again", "b": "b", "c": "c", "d": "d", "e": "e", "f": "f", "g": "g"},
			plans:   []core.LoopPlan{{Size: looprules.Small}, {Size: looprules.Medium, MinTodos: 2}, {Size: looprules.Large, MinTodos: 2, NeedsPlanPage: true}, {Size: looprules.Large, MinTodos: 2, NeedsPlanPage: true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := request(t)
			r.Loop, r.AllowWrite, r.AllowExec = core.LoopRequest{Version: 1}, true, true
			r.Prompt = "Update the requested page"
			r.Unattended = tc.name == "new project"
			if tc.name == "delegated write" {
				r.MaxTasks = 1
			}
			if !tc.empty {
				if err := os.WriteFile(filepath.Join(r.Workspace, "seed"), []byte("existing"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			e := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
				if strings.Count(in.System, turnpolicy.InteractiveInstructions) != 1 || strings.Contains(in.System, "Current mode:") {
					return provider.Turn{}, fmt.Errorf("loop policy missing, duplicated, or mixed with legacy mode")
				}
				if in.Messages[len(in.Messages)-1].Role == provider.User {
					return provider.Turn{ToolCalls: tc.calls}, nil
				}
				return provider.Turn{Text: "done"}, nil
			}})
			run := offerRun(t, e, r)
			if run.State != core.Completed {
				t.Fatalf("state=%s: %s", run.State, run.Error)
			}
			var plans []core.LoopPlan
			results := map[string]bool{}
			for _, ev := range runEvents(t, e, run.ID) {
				if ev.LoopPlan != nil {
					plans = append(plans, *ev.LoopPlan)
				}
				if ev.Brief != nil && tc.name == "default" && (ev.Brief.Goal != r.Prompt || ev.Brief.Validate() != nil) {
					t.Fatalf("default brief did not preserve request: %+v", ev.Brief)
				}
				if m := ev.Message; m != nil && m.Role == provider.ToolRole {
					results[m.ToolCallID] = true
					hint, deny := tc.refused[m.ToolCallID]
					if m.IsError != deny || !strings.Contains(m.Content, hint) {
						t.Fatalf("%s: %s", m.ToolCallID, m.Content)
					}
				}
			}
			if !reflect.DeepEqual(plans, tc.plans) || len(results) != len(tc.calls) {
				t.Fatalf("plans=%+v results=%v", plans, results)
			}
			files, err := os.ReadDir(r.Workspace)
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			for _, f := range files {
				if f.Name() == "seed" {
					continue
				}
				data, err := os.ReadFile(filepath.Join(r.Workspace, f.Name()))
				want, ok := tc.saved[f.Name()]
				if err != nil || !ok || string(data) != want {
					t.Fatalf("unexpected file %s: %q, %v", f.Name(), data, err)
				}
				count++
			}
			if count != len(tc.saved) {
				t.Fatalf("got %d files; want %v", count, tc.saved)
			}
		})
	}
}

func TestLoopUndoWithoutBriefStillGatesNewWrites(t *testing.T) {
	cfg := changePorts()
	cfg.TurnUndo = func(context.Context, core.RunID, core.SavePoint, core.TurnRange) (core.TurnUndo, error) {
		return core.TurnUndo{Commit: "reverted", Files: []string{"page"}}, nil
	}
	e, submit := changeThread(t, cfg)
	r := existingBriefRequest(t)
	r.AllowWrite, r.Loop.Version = true, 1
	r.Unattended = true
	first := submit(r, saveBrief(), saveWrite("seed", "page"))
	changeResult(t, e, first, "seed", false)
	r.SessionID = first.SessionID

	run := submit(r, undoCall(first.ID), saveWrite("new-write", "new-file"))
	if u := undoReceipt(t, e, run, first.ID); u.Commit != "reverted" {
		t.Fatalf("undo without a brief did not reach the port: %+v", u)
	}
	if msg := changeResult(t, e, run, "new-write", true); !strings.Contains(msg, "use set_brief") {
		t.Fatalf("expected a missing-brief refusal for the new write: %s", msg)
	}
}

func pairedLoopDecision(t *testing.T, e *core.Engine, workspace string) (string, func(core.Run, core.ApprovalDecision) error) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "control")
	storagecheck.OK(t, control.Initialize(dir))
	store, err := control.Open(dir)
	storagecheck.OK(t, err)
	t.Cleanup(func() { storagecheck.OK(t, store.Close()) })
	token, err := control.ReadOperatorToken(dir)
	storagecheck.OK(t, err)
	operator, err := store.Authenticate(token)
	storagecheck.OK(t, err)
	keys, err := store.SetupClient(operator, "screen")
	storagecheck.OK(t, err)
	task, err := store.Authenticate(keys.Task.Token)
	storagecheck.OK(t, err)
	_, challenge, err := task.BeginPairing(t.Context(), workspace, control.EffectSubject{})
	storagecheck.OK(t, err)
	manager, pair, err := store.AuthenticateDecision(t.Context(), p.PairingResponse(challenge, workspace, keys.Management.Token))
	storagecheck.OK(t, err)
	return keys.Task.Client.ID, func(run core.Run, d core.ApprovalDecision) error {
		_, err := core.DecidePaired(t.Context(), e, pair, manager, run, d, core.MutationRecord{Key: d.RequestID, Digest: d.SHA256})
		return err
	}
}

func TestLoopInterviewBeforeFirstChange(t *testing.T) {
	for _, name := range []string{"answer", "skip", "also needs research", "unattended", "small edit"} {
		t.Run(name, func(t *testing.T) {
			r := request(t)
			r.Loop.Version, r.AllowWrite = 1, true
			r.Unattended = name == "unattended"
			if name == "small edit" {
				if err := os.WriteFile(filepath.Join(r.Workspace, "page"), []byte("before"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			r.Research = name == "also needs research"
			if r.Research {
				r.Loop.Reads = 2
			}
			interview := !r.Unattended && name != "small edit"
			b := studyBrief(t, looprules.NewProduct)
			if name == "small edit" {
				b = toolCall(t, "brief", "set_brief", looprules.Brief{Kind: looprules.Change, Scale: looprules.SmallChange, Goal: "Edit the page",
					ForWhom: "owner", DoneWhen: []string{"updated"}, FilesEstimate: 1, OpenChoices: []string{"Title color"}})
			}
			calls := []provider.ToolCall{b}
			if interview {
				ask := toolCall(t, "audience", "ask_user", core.QuestionSpec{Title: "Audience", Prompt: "Who will use this page?", Required: true,
					Options: []core.QuestionOption{
						{ID: "me", Label: "Just me (Recommended)", Description: "One list of my own tasks."},
						{ID: "team", Label: "My team", Description: "See who is doing each task."},
						{ID: "either", Label: "Let Biv decide", Description: "Pick a starting point for me."},
					}})
				calls = append(calls, saveWrite("early", "early"), ask)
			}
			calls = append(calls, saveWrite("final", "page"))
			if name == "small edit" {
				calls = append(calls, toolCall(t, "revision", "set_brief", looprules.Brief{Kind: looprules.Change, Scale: looprules.SmallChange,
					Goal: "Edit the pages", ForWhom: "owner", DoneWhen: []string{"updated"}, FilesEstimate: 3,
					OpenChoices: []string{"Title color"}}), saveWrite("later", "second"))
			}
			model, _ := recordCalls(provider.Turn{ToolCalls: calls}, provider.Turn{Text: "done"})
			delivered := make(chan string, 1)
			if name == "skip" {
				next := model
				model = backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
					for _, m := range in.Messages {
						if m.Role == provider.ToolRole && m.ToolCallID == "audience" {
							select {
							case delivered <- m.Content:
							default:
							}
						}
					}
					return next.Complete(ctx, in, nil)
				}}
			}
			e := budgetEngine(t, model)
			var decide func(core.Run, core.ApprovalDecision) error
			if name == "small edit" {
				r.ClientID, decide = pairedLoopDecision(t, e, r.Workspace)
			}
			run, err := e.Submit(t.Context(), r)
			if err != nil {
				t.Fatal(err)
			}
			if interview {
				confirmReply(t, e, run.ID, confirmCardFor(t, e, run.ID, "early"), "")
				ev := runEvent(t, e, run.ID, func(ev core.Event) bool { return ev.Question != nil && ev.Question.ToolCallID == "audience" })
				if _, err := os.Stat(filepath.Join(r.Workspace, "early")); !os.IsNotExist(err) {
					t.Fatalf("first write ran before the interview: %v", err)
				}
				ans := answerFor(ev)
				if name == "skip" {
					if !ev.Question.Spec.Required {
						t.Fatal("required interview lost its requirement")
					}
					ans.Skipped = true
				} else {
					ans.Choices = []string{"me"}
				}
				if _, err := e.AnswerQuestion(t.Context(), run.ID, ans); err != nil {
					t.Fatal(err)
				}
			} else if name == "small edit" {
				ev := runEvent(t, e, run.ID, func(ev core.Event) bool { return ev.Kind == "approval_requested" })
				if !core.IsProtectedApproval(ev.Approval.ID) || ev.Approval.ToolCall.ID != "final" {
					t.Fatal(ev.Approval)
				}
				if err := decide(run, approvalInput(ev, "approve")); err != nil {
					t.Fatal(err)
				}
			}
			if run = completed(t, e, run.ID); run.State != core.Completed {
				t.Fatalf("%s: %s", run.State, run.Error)
			}
			var result struct {
				Research looprules.Requirements
				Next     string
			}
			if err := json.Unmarshal([]byte(changeResult(t, e, run, "brief", false)), &result); err != nil {
				t.Fatal(err)
			}
			if result.Research.NeedsInterview != interview || result.Research.NeedsRead != r.Research ||
				strings.Contains(result.Next, "ask_user") != interview {
				t.Fatalf("unexpected requirements or next action: %+v", result)
			}
			if interview && !strings.Contains(changeResult(t, e, run, "early", true), "ask_user") {
				t.Fatal("first write did not point to the interview")
			}
			if name == "skip" {
				select {
				case data := <-delivered:
					var got core.QuestionAnswer
					if err := json.Unmarshal([]byte(data), &got); err != nil || !got.Skipped {
						t.Fatalf("model's tool result: %+v, %v", got, err)
					}
				default:
					t.Fatal("model did not receive the skipped result")
				}
			}
			if name == "small edit" {
				result.Next = ""
				if err := json.Unmarshal([]byte(changeResult(t, e, run, "revision", false)), &result); err != nil || result.Research.NeedsInterview || strings.Contains(result.Next, "ask_user") {
					t.Fatalf("revision reinstated first-change requirement: %+v, %v", result, err)
				}
				changeResult(t, e, run, "later", false)
			}
			if r.Research {
				if !strings.Contains(changeResult(t, e, run, "final", true), core.ResearchFirst) {
					t.Fatal("interview waived research")
				}
			} else if name == "skip" {
				changeResult(t, e, run, "final", true)
				if _, err := os.Stat(filepath.Join(r.Workspace, "page")); !os.IsNotExist(err) {
					t.Fatalf("write after deferral: %v", err)
				}
			} else {
				changeResult(t, e, run, "final", false)
				if data, err := os.ReadFile(filepath.Join(r.Workspace, "page")); err != nil || string(data) != "saved" {
					t.Fatalf("write did not reach the workspace: %q, %v", data, err)
				}
			}
		})
	}
}

func TestLoopToolReplacementsSurviveRestart(t *testing.T) {
	calls := []provider.ToolCall{
		{ID: "brief", Name: "set_brief", Arguments: json.RawMessage(`{"kind":"answer","goal":"Explain","for_whom":"owner","done_when":["understood"],"files_estimate":0}`)},
		{ID: "bad-brief", Name: "set_brief", Arguments: json.RawMessage(`{"kind":"answer","goal":"Explain","for_whom":"owner","done_when":[],"files_estimate":0}`)},
		{ID: "first", Name: "set_todo", Arguments: json.RawMessage(`{"items":[{"id":"A","title":"Read","status":"doing"}]}`)},
		{ID: "replace", Name: "set_todo", Arguments: json.RawMessage(`{"items":[{"id":"B","title":"Check","status":"pending"}]}`)},
		{ID: "bad-todo", Name: "set_todo", Arguments: json.RawMessage(`{"items":[{"id":"B","title":"Check","status":"unknown"}]}`)},
		{ID: "missing", Name: "set_todo", Arguments: json.RawMessage(`{}`)},
		{ID: "null", Name: "set_todo", Arguments: json.RawMessage(`{"items":null}`)},
		{ID: "clear", Name: "set_todo", Arguments: json.RawMessage(`{"items":[]}`)},
		{ID: "finish", Name: "set_todo", Arguments: json.RawMessage(`{"items":[{"id":"C","title":"Explain","status":"done"}]}`)},
	}
	wantErrors := map[string]string{"bad-brief": "done_when must contain", "bad-todo": "unknown todo status",
		"missing": "requires an items array", "null": "requires an items array"}
	dir := t.TempDir()
	var id core.RunID
	if !t.Run("invoke", func(t *testing.T) {
		adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
			if in.Messages[len(in.Messages)-1].Role == provider.User {
				return provider.Turn{ToolCalls: calls}, nil
			}
			return provider.Turn{Text: "done"}, nil
		}}
		e, err := newTestEngine(t, t.Context(), core.Config{Directory: dir, Credentials: credentials{},
			Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}})
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := e.Close(); err != nil {
				t.Error(err)
			}
		}()
		r := request(t)
		r.Loop = core.LoopRequest{Version: 1}
		run := offerRun(t, e, r)
		if run.State != core.Completed {
			t.Fatalf("%s: %s", run.State, run.Error)
		}
		id = run.ID
		var n int
		for _, ev := range runEvents(t, e, id) {
			m := ev.Message
			if m == nil || m.Role != provider.ToolRole {
				continue
			}
			if n >= len(calls) || m.ToolCallID != calls[n].ID {
				t.Fatalf("unexpected tool result: %+v", m)
			}
			want, rejected := wantErrors[m.ToolCallID]
			if m.IsError != rejected || rejected && !strings.Contains(m.Content, want) {
				t.Fatalf("%s: error=%t content=%q; want error=%t %q", m.ToolCallID, m.IsError, m.Content, rejected, want)
			}
			n++
		}
		if n != len(calls) {
			t.Fatalf("got %d of %d tool results", n, len(calls))
		}
	}) {
		return
	}
	e, err := newTestEngine(t, t.Context(), core.Config{Directory: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	}()
	var briefs []*looprules.Brief
	var lists [][]looprules.Todo
	for _, ev := range runEvents(t, e, id) {
		switch ev.Kind {
		case "brief":
			briefs = append(briefs, ev.Brief)
		case "todo":
			lists = append(lists, ev.Todo)
		}
	}
	wantBrief := &looprules.Brief{Kind: looprules.Answer, Goal: "Explain", ForWhom: "owner", DoneWhen: []string{"understood"}}
	if !reflect.DeepEqual(briefs, []*looprules.Brief{wantBrief}) {
		t.Fatalf("unexpected briefs after restart: %+v", briefs)
	}
	wantLists := [][]looprules.Todo{
		{{ID: "A", Title: "Read", Status: looprules.Doing}},
		{{ID: "B", Title: "Check", Status: looprules.Pending}},
		{},
		{{ID: "C", Title: "Explain", Status: looprules.Done}},
	}
	if !reflect.DeepEqual(lists, wantLists) {
		t.Fatalf("checklist history after restart: %#v, want %#v", lists, wantLists)
	}
}
