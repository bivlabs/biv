package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
)

func TestResearchGateLessonAndRestart(t *testing.T) {
	q := searchRequest(t, provider.OAuth, "search", "fresh")
	q.Mode = "work"
	q.MemoryScope = "workspace"
	q.AllowMemoryWrite = true
	q.AllowWrite = true
	q.MaxTurns = 5
	q.Research = true
	q.Loop = core.LoopRequest{Version: 1, Reads: 8}
	q.OwnerInput = &core.OwnerInput{}
	q.Prompt = "I am an experienced developer. Use go test ./..."
	if err := os.WriteFile(filepath.Join(q.Workspace, "seed"), []byte("seed"), 0600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	call := func(id, name, args string) provider.ToolCall {
		return provider.ToolCall{ID: id, Name: name, Arguments: json.RawMessage(args)}
	}
	brief := func(learned string) provider.ToolCall {
		return call("brief", "set_brief", `{"kind":"change","scale":"small_change","goal":"Update","for_whom":"owner","done_when":["visible"],"files_estimate":3,"unfamiliar":["fixture"]`+learned+`}`)
	}
	write := func(id string) provider.ToolCall {
		return call(id, "write_file", fmt.Sprintf(`{"path":%q,"content":"changed"}`, id))
	}
	open := func(t *testing.T, b backend) *core.Engine {
		t.Helper()
		e, err := newTestEngine(t, t.Context(), core.Config{Directory: dir, Credentials: credentials{}, Backends: map[provider.Name]provider.Backend{provider.OpenAI: searchBackend{b}}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := e.Close(); err != nil {
				t.Error(err)
			}
		})
		return e
	}
	if !t.Run("learn", func(t *testing.T) {
		b, seen := recordCalls(provider.Turn{ToolCalls: []provider.ToolCall{brief(""), write("denied")}}, provider.Turn{Hosted: []provider.HostedCall{{Call: call("fetch", "WebFetch", `{"url":"https://docs.example/guide"}`), Result: "Fixture: a blue widget uses mode seven."}}, ToolCalls: []provider.ToolCall{brief(`,"learned":[{"item":"fixture","takeaway":"Invented result.","quote":"not on the page"},{"item":"fixture","takeaway":"Blue widgets use mode seven.","quote":"blue widget uses mode seven"}]`), write("allowed")}}, provider.Turn{Text: "Finished."})
		e := open(t, b)
		run := offerRun(t, e, q)
		if run.State != core.Completed {
			t.Fatalf("%s: %s", run.State, run.Error)
		}
		var refused, source, dropped bool
		for _, ev := range runEvents(t, e, run.ID) {
			if m := ev.Message; m != nil && m.ToolCallID == "denied" {
				refused = m.IsError && strings.Contains(m.Content, "research source")
			}
			if ev.ResearchSummary != nil {
				source = strings.Join(ev.ResearchSummary.Hosts, ",") == "docs.example"
			}
			if ev.Kind == "research_memory" && strings.Contains(ev.Text, "dropped") {
				dropped = true
			}
		}
		if !refused || !source || !dropped {
			t.Fatalf("refused=%t source=%t dropped=%t", refused, source, dropped)
		}
		if _, err := os.Stat(filepath.Join(q.Workspace, "denied")); !os.IsNotExist(err) {
			t.Fatal("first change ran", err)
		}
		if _, err := os.Stat(filepath.Join(q.Workspace, "allowed")); err != nil {
			t.Fatal(err)
		}
		entry, err := e.Memory.Get(memory.Key{Scope: "workspace", Workspace: q.Workspace, ID: "lesson-fixture"})
		if err != nil || entry.Content != "Blue widgets use mode seven." || entry.Metadata.Sources[0].Quote != "blue widget uses mode seven" {
			t.Fatalf("lesson=%+v, err=%v", entry, err)
		}
		exp, err := e.Memory.Get(memory.Key{Scope: "workspace", Workspace: q.Workspace, ID: "fact-user-experience"})
		if err != nil || exp.Content != "experienced" {
			t.Fatalf("experience=%+v %v", exp, err)
		}
		calls := seen()
		if calls[1].search == nil || calls[1].search.Limit != 2 {
			t.Fatalf("quick cap=%+v", calls[1].search)
		}
	}) {
		return
	}
	t.Run("recall", func(t *testing.T) {
		q.RequestID = "remember"
		q.Prompt = "Update the fixture again"
		b, seen := recordCalls(provider.Turn{ToolCalls: []provider.ToolCall{brief(""), write("recalled")}}, provider.Turn{Text: "Finished."})
		e := open(t, b)
		run := offerRun(t, e, q)
		if _, err := os.Stat(filepath.Join(q.Workspace, "recalled")); err != nil {
			t.Fatal(err)
		}
		if seen()[1].search != nil {
			t.Fatal("fresh lesson did not suppress lookup")
		}
		var waiver uint64
		for _, ev := range runEvents(t, e, run.ID) {
			if ev.ResearchWaiver == "fresh_lessons" {
				waiver = ev.Sequence
			}
			if m := ev.Message; m != nil && m.ToolCallID == "brief" && strings.Contains(m.Content, "Blue widgets use mode seven.") && strings.Contains(m.Content, "recall_only") {
				if waiver == 0 || waiver >= ev.Sequence {
					t.Fatal("missing prior recall waiver")
				}
				return
			}
		}
		t.Fatal("lesson did not reach the model")
	})
}
func TestResearchNearLimitIsAdmittedWithoutLookup(t *testing.T) {
	q := searchRequest(t, provider.OAuth, "search")
	q.Unattended = true
	if err := os.WriteFile(filepath.Join(q.Workspace, "seed"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	q.Mode = "work"
	q.AllowWrite = true
	q.Research = true
	q.Loop = core.LoopRequest{Version: 1, Reads: 8}
	b, seen := recordCalls(provider.Turn{ToolCalls: []provider.ToolCall{{ID: "b", Name: "set_brief", Arguments: json.RawMessage(`{"kind":"change","scale":"small_change","goal":"Build","for_whom":"owner","done_when":["exists"],"files_estimate":6,"plan_page":"Create and check."}`)}, {ID: "no", Name: "read_source", Arguments: json.RawMessage(`{"url":"invalid"}`)}, {ID: "yes", Name: "write_file", Arguments: json.RawMessage(`{"path":"output","content":"ok"}`)}}}, provider.Turn{Text: "Finished."})
	e := budgetEngine(t, searchBackend{b})
	err := e.Quota.Record(quota.Status{Provider: string(q.Provider), Auth: "oauth", Source: "response", ObservedAt: time.Now(), Windows: []quota.Window{{Name: "weekly", UsedPercent: 97}}})
	if err != nil {
		t.Fatal(err)
	}
	run := offerRun(t, e, q)
	if run.State != core.Completed || run.Request.Loop.Reads != 0 {
		t.Fatalf("run=%+v", run)
	}
	retry, err := e.Submit(context.Background(), q)
	if err != nil || retry.ID != run.ID {
		t.Fatalf("retry %s %v", retry.ID, err)
	}
	for _, in := range seen() {
		if in.search != nil {
			t.Fatal("hosted search offered")
		}
	}
	notice := 0
	for _, ev := range runEvents(t, e, run.ID) {
		if ev.SourceRead != nil || ev.ResearchRead != nil {
			t.Fatal("lookup executed")
		}
		if ev.ResearchWaiver == "near_limit" && ev.Text != "" {
			notice++
		}
	}
	if notice != 1 {
		t.Fatalf("notices=%d", notice)
	}
	if _, err := os.Stat(filepath.Join(q.Workspace, "output")); err != nil {
		t.Fatal(err)
	}
}

func TestLoopRememberedTopicAnswersWithoutQuestion(t *testing.T) {
	f := newBundleFixture(t)
	f.adopt(t, "preference", "preference-theme", "workspace", "The owner prefers dark pages.", "I prefer dark pages.")
	q := request(t)
	q.Workspace = f.workspace
	q.MemoryScope = "workspace"
	q.Loop = core.LoopRequest{Version: 1, Reads: 4}
	q.Prompt = `call ask_user {"topic":"theme","title":"Theme","prompt":"Which theme?","options":[],"multi_select":false,"required":true}`
	run := offerRun(t, f.engine, q)
	if run.State != core.Completed {
		t.Fatalf("run %s: %s", run.State, run.Error)
	}
	found := false
	for _, ev := range runEvents(t, f.engine, run.ID) {
		if ev.Question != nil {
			t.Fatal("asked again")
		}
		if m := ev.Message; m != nil && m.ToolCallID == "call" && strings.Contains(m.Content, "The owner prefers dark pages.") {
			found = true
		}
	}
	if !found {
		t.Fatal("recorded preference was not returned")
	}
}

func TestLoopQuietExperiencePersistsAnObservationNotAnOwnerClaim(t *testing.T) {
	q := request(t)
	q.Loop = core.LoopRequest{Version: 1, Reads: 2}
	q.MemoryScope = "workspace"
	q.AllowMemoryWrite = true
	q.OwnerInput = &core.OwnerInput{}
	q.Prompt = "Please use GO TEST ./... to check this."
	brief := provider.ToolCall{ID: "b", Name: "set_brief", Arguments: json.RawMessage(`{"kind":"answer","goal":"Explain","for_whom":"owner","done_when":["explained"],"files_estimate":0}`)}
	turn := provider.Turn{ToolCalls: []provider.ToolCall{brief}}
	b, _ := recordCalls(turn, provider.Turn{Text: "Understood."}, turn, provider.Turn{Text: "Understood."})
	e := budgetEngine(t, b)
	if run := offerRun(t, e, q); run.State != core.Completed {
		t.Fatal(run.Error)
	}
	entry, err := e.Memory.Get(memory.Key{Scope: "workspace", Workspace: q.Workspace, ID: "fact-user-experience"})
	if err != nil || entry.Metadata.Kind != "observed" || entry.Metadata.Sources[0].Quote != "GO TEST" {
		t.Fatalf("experience %+v, %v", entry, err)
	}
	q.RequestID = "again"
	q.Prompt = "Explain the files."
	run := offerRun(t, e, q)
	for _, ev := range runEvents(t, e, run.ID) {
		if ev.BriefResearch != nil && ev.BriefResearch.Experience.Inferred == "some" && ev.BriefResearch.Experience.Correction == "" {
			return
		}
	}
	t.Fatal("observation not reused")
}
