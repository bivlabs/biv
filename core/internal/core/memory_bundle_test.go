package core_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

type bundleFixture struct {
	*recordFixture
	offset     atomic.Int64
	directory  string
	commits    core.CommitFeed
	secondFeed core.CommitFeed
	inputs     []provider.Input
}

func newBundleFixture(t *testing.T, configure ...func(*core.Config)) *bundleFixture {
	t.Helper()
	f := &bundleFixture{recordFixture: &recordFixture{workspace: request(t).Workspace, release: make(chan struct{})}}
	complete := func(_ context.Context, in provider.Input) (provider.Turn, error) {
		f.mu.Lock()
		f.inputs = append(f.inputs, provider.Input{System: in.System, Messages: slices.Clone(in.Messages)})
		f.mu.Unlock()
		last := in.Messages[len(in.Messages)-1]
		if gated(last) {
			last = in.Messages[len(in.Messages)-2]
		}
		if last.Role != provider.User {
			return provider.Turn{Text: "done"}, nil
		}
		switch prompt := last.Content; {
		case prompt == "extract":
			f.mu.Lock()
			defer f.mu.Unlock()
			return provider.Turn{Text: f.reply}, nil
		case strings.HasPrefix(prompt, "read "):
			path, pages, _ := strings.Cut(strings.TrimPrefix(prompt, "read "), " pages ")
			read := map[string]string{"path": path}
			if pages != "" {
				read["pages"] = pages
			}
			arguments, err := json.Marshal(read)
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "read", Name: "read_file", Arguments: arguments}}}, err
		case strings.HasPrefix(prompt, "agent says: "):
			return provider.Turn{Text: strings.TrimPrefix(prompt, "agent says: ")}, nil
		case strings.HasPrefix(prompt, "call "):
			name, arguments, _ := strings.Cut(strings.TrimPrefix(prompt, "call "), " ")
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "call", Name: name, Arguments: json.RawMessage(arguments)}}}, nil
		case prompt == "delegate":
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "spawn", Name: "task_spawn", Arguments: json.RawMessage(
				`{"request_id":"child","prompt":"child work","max_turns":1,"max_tokens":100,"timeout_seconds":10}`)}}}, nil
		}
		return provider.Turn{Text: "done"}, nil
	}
	adapter := compactBackend{backend: backend{complete}, compact: func(context.Context, provider.Input) (provider.Compacted, error) {
		return provider.Compacted{Messages: []provider.Message{{Role: provider.User, Content: "summary of earlier work"}}}, nil
	}}
	f.directory = t.TempDir()
	config := core.Config{Directory: f.directory, Credentials: credentials{}, PolicyRaceExitDelay: new(time.Duration), Control: goalFixtureAuthority(t),
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter},
		Commits:  []*core.CommitFeed{&f.commits, &f.secondFeed},
		Clock:    func() time.Time { return time.Now().Add(time.Duration(f.offset.Load())) }}
	for _, change := range configure {
		change(&config)
	}
	engine, err := newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	f.engine = engine
	return f
}

func (f *bundleFixture) adopt(t *testing.T, kind, name, scope, content, said string) memory.Entry {
	t.Helper()
	run, event := f.owner(t, said)
	item := expectStatus(t, f.decide(t, proposed("add", kind, name, scope, "explicit", content, pointAt(run, event, said))), "adopted", "")
	return *item.Entry
}

type memoryView struct {
	run        core.Run
	bundles    []*core.MemoryBundle
	projection *core.MemoryProjection
	system     string
}

func (v memoryView) segment() string {
	start := strings.Index(v.system, memory.BundleHeader)
	if start < 0 {
		return ""
	}
	end := strings.Index(v.system[start:], "\n\nMemory references")
	return v.system[start : start+end]
}

func (v memoryView) loaded() []string {
	var names []string
	for _, entry := range v.bundles[len(v.bundles)-1].Entries {
		names = append(names, entry.ID)
	}
	slices.Sort(names)
	return names
}

func excludedFor(excluded []memory.Exclusion, id string) string {
	for _, exclusion := range excluded {
		if exclusion.ID == id {
			return exclusion.Reason
		}
	}
	return ""
}

func viewRun(t *testing.T, engine *core.Engine, id core.RunID) memoryView {
	t.Helper()
	view := memoryView{run: completed(t, engine, id)}
	if view.run.State != core.Completed {
		t.Fatalf("run ended %s: %s", view.run.State, view.run.Error)
	}
	_, events, _, err := engine.Snapshot(id, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		switch {
		case event.Bundle != nil:
			view.bundles = append(view.bundles, event.Bundle)
		case event.Memory != nil:
			view.projection = event.Memory
		case event.Prefix != nil:
			view.system = event.Prefix.System
		}
	}
	return view
}

func (f *bundleFixture) memoryRun(t *testing.T, mutate func(*core.Request)) memoryView {
	t.Helper()
	run := f.submit(t, func(r *core.Request) {
		r.Prompt, r.MemoryScope = "continue", "all"
		mutate(r)
	})
	return viewRun(t, f.engine, run.ID)
}

func TestMemoryBundleLoadsOnlyAdoptedRecords(t *testing.T) {
	f := newBundleFixture(t)
	f.adopt(t, "boundary", "boundary-photos-files", "user", "Photos 파일은 지우지 마", "Photos 파일은 지우지 마")
	f.adopt(t, "agreement", "agreement-raw-json", "user", "Raw JSON is never shown on screen.", "화면에 원시 JSON 보이지 마")
	f.adopt(t, "intent", "intent-memory-scope", "workspace", "Biv memory is designed for Biv alone.", "사푀르 독립으로 바라봐줘")

	run, event := f.owner(t, "오 이렇게 표로 보니까 좋네")
	expectStatus(t, f.decide(t, proposed("add", "preference", "preference-tables", "user", "inferred",
		"The owner prefers answers laid out as tables.", pointAt(run, event, "표로 보니까 좋네"))), "held", "")
	expectStatus(t, f.decide(t, proposed("add", "preference", "preference-korean", "user", "explicit",
		"표로 답하기", pointAt(run, event, "표로 보니까 좋네"))), "rejected", "text_not_english")

	host := f.adopt(t, "preference", "preference-quiet", "user", "The owner wants quiet output.", "조용하게 보여줘")
	agentRun, _ := f.said(t, "agent says: The owner wants verbose output.", nil)
	reply := runEvent(t, f.engine, agentRun, func(e core.Event) bool { return e.Message != nil && e.Message.Role == provider.Assistant })
	revise := proposed("revise", "preference", "preference-quiet", host.Scope, "observed", "The owner wants verbose output.",
		pointAt(agentRun, reply, "verbose output"))
	revise.ExpectedRevision = host.Revision
	expectStatus(t, f.decide(t, revise), "unresolved", "")

	old := f.adopt(t, "boundary", "boundary-old-rule", "user", "예전 폴더는 건드리지 마", "예전 폴더는 건드리지 마")
	lift, liftEvent := f.owner(t, "이제 예전 폴더 건드려도 돼")
	retract := proposed("retract", "boundary", "boundary-old-rule", old.Scope, "explicit", "",
		pointAt(lift, liftEvent, "이제 예전 폴더 건드려도 돼"))
	retract.ExpectedRevision = old.Revision
	expectStatus(t, f.decide(t, retract), "adopted", "")

	today, todayEvent := f.owner(t, "오늘까지는 배포하지 마")
	expectStatus(t, f.decide(t, memory.ExtractionChange{Op: "add", Type: "boundary", Name: "boundary-deploy-today",
		Scope: "workspace", Kind: "explicit", Content: "오늘까지는 배포하지 마", Reason: "Deploys are paused", Until: "오늘까지",
		Sources: []memory.ExtractionSource{pointAt(today, todayEvent, "오늘까지는 배포하지 마")}}), "adopted", "")
	f.offset.Store(int64(48 * time.Hour))

	view := f.memoryRun(t, func(*core.Request) {})
	if got := view.loaded(); !slices.Equal(got, []string{"agreement-raw-json", "boundary-photos-files", "intent-memory-scope"}) {
		t.Fatalf("loaded %v", got)
	}
	bundle := view.bundles[0]
	for id, reason := range map[string]string{"preference-tables": "held", "preference-quiet": "unresolved",
		"boundary-old-rule": "retracted", "boundary-deploy-today": "expired"} {
		if got := excludedFor(bundle.Excluded, id); got != reason {
			t.Fatalf("%s excluded as %q, want %q", id, got, reason)
		}
	}
	if excludedFor(bundle.Excluded, "preference-korean") != "" || strings.Contains(view.system, "표로 답하기") {
		t.Fatal("a rejected record reached the bundle")
	}
	segment := view.segment()
	if !strings.Contains(segment, "Photos 파일은 지우지 마") || strings.Contains(segment, "tables") ||
		strings.Contains(segment, "quiet") || strings.Contains(segment, "예전 폴더") || strings.Contains(segment, "배포") {
		t.Fatalf("bundle text is wrong:\n%s", segment)
	}
	encoded, err := json.Marshal(bundle)
	if err != nil || strings.Contains(string(encoded), "Photos") || strings.Contains(string(encoded), "Raw JSON") {
		t.Fatalf("the bundle event carries record text: %s", encoded)
	}
	if bundle.Point != core.BundleNewSession || bundle.Caller != "owner" || bundle.Bytes != len(segment) || len(bundle.Budgets) != 4 {
		t.Fatalf("bundle record: %+v (segment %d bytes)", bundle, len(segment))
	}
}

func TestMemoryBundleRefreshPointsKeepItFixedBetween(t *testing.T) {
	f := newBundleFixture(t)
	f.adopt(t, "boundary", "boundary-photos-files", "user", "Photos 파일은 지우지 마", "Photos 파일은 지우지 마")
	first := f.memoryRun(t, func(*core.Request) {})
	if b := first.bundles[0]; b.Point != core.BundleNewSession || len(b.Entries) != 1 {
		t.Fatalf("new session bundle: %+v", b)
	}
	f.adopt(t, "boundary", "boundary-no-deploy", "workspace", "배포하지 마", "배포하지 마")
	session := func(r *core.Request) { r.SessionID = first.run.SessionID }

	second := f.memoryRun(t, session)
	if b := second.bundles[0]; b.Point != core.BundleReused || b.From == nil || b.From.RunID != first.run.ID ||
		b.SHA256 != first.bundles[0].SHA256 || second.segment() != first.segment() || strings.Contains(second.segment(), "배포하지 마") {
		t.Fatalf("a continuation changed the bundle: %+v\n%s", b, second.segment())
	}

	boundaries := func(r *core.Request) { session(r); r.MemoryTypes = []string{"boundary"} }
	third := f.memoryRun(t, boundaries)
	if b := third.bundles[0]; b.Point != core.BundleSelectionChanged || len(b.Entries) != 2 {
		t.Fatalf("a changed selection kept the old bundle: %+v", b)
	}

	f.adopt(t, "boundary", "boundary-no-push", "user", "푸시하지 마", "푸시하지 마")
	fourth := f.memoryRun(t, func(r *core.Request) { boundaries(r); r.Compact = true })
	if len(fourth.bundles) != 2 || fourth.bundles[0].Point != core.BundleReused || fourth.bundles[1].Point != core.BundleCompaction ||
		len(fourth.bundles[1].Entries) != 3 || !strings.Contains(fourth.segment(), "푸시하지 마") {
		t.Fatalf("compaction did not refresh the bundle: %+v", fourth.bundles)
	}

	f.adopt(t, "boundary", "boundary-no-delete", "user", "삭제하지 마", "삭제하지 마")
	f.offset.Store(int64(core.ReopenAfter))
	fifth := f.memoryRun(t, boundaries)
	if b := fifth.bundles[0]; b.Point != core.BundleReopened || len(b.Entries) != 4 {
		t.Fatalf("a reopened session kept the old bundle: %+v", b)
	}
}

func TestMemoryBundleSubtaskLoadsBoundariesAndAgreements(t *testing.T) {
	f := newBundleFixture(t)
	f.adopt(t, "boundary", "boundary-photos-files", "user", "Photos 파일은 지우지 마", "Photos 파일은 지우지 마")
	f.adopt(t, "agreement", "agreement-raw-json", "user", "Raw JSON is never shown on screen.", "화면에 원시 JSON 보이지 마")
	f.adopt(t, "intent", "intent-memory-scope", "workspace", "Biv memory is designed for Biv alone.", "사푀르 독립으로 바라봐줘")
	f.adopt(t, "preference", "preference-tables", "user", "The owner prefers answers laid out as tables.", "표로 답해줘")
	parent := f.memoryRun(t, func(r *core.Request) { r.Prompt, r.MaxTasks, r.MaxTurns = "delegate", 1, 4 })
	if got := parent.loaded(); len(got) != 4 {
		t.Fatalf("parent loaded %v", got)
	}
	var childID core.RunID
	for _, run := range f.engine.List() {
		if run.ParentRunID == parent.run.ID {
			childID = run.ID
		}
	}
	if childID == "" {
		t.Fatal("the parent did not delegate")
	}
	child := viewRun(t, f.engine, childID)
	b := child.bundles[0]
	if b.Point != core.BundleSubtask || b.Caller != "subtask" ||
		!slices.Equal(child.loaded(), []string{"agreement-raw-json", "boundary-photos-files"}) ||
		excludedFor(b.Excluded, "intent-memory-scope") != "subtask" || excludedFor(b.Excluded, "preference-tables") != "subtask" {
		t.Fatalf("subtask bundle: %+v %v", b, child.loaded())
	}
}

func TestMemoryBundleAgentClientLoadsCommitmentsAtOwnerScope(t *testing.T) {
	f := newBundleFixture(t)
	legacyUser := func(kind, name, content, said string) {
		run, event := f.owner(t, said)
		pointed := pointAt(run, event, said)
		extraction := f.extraction(t, proposed("add", kind, name, "user", "explicit", content, pointed))
		raw, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		change := memory.Change{Key: memory.Key{Scope: "user", ID: name}, RequestID: "extract-0", Content: content,
			Metadata: &memory.Metadata{V: memory.TypedVersion, Type: kind, UID: "m-" + strings.Repeat(kind[:1], 20),
				Kind: "explicit", State: "active", Reason: "Existing user record",
				Sources: []memory.Source{{Workspace: f.workspace, RunID: string(run), Sequence: event.Sequence,
					SHA256: fmt.Sprintf("%x", sha256.Sum256(raw)), Quote: said,
					Start: pointed.Start, End: pointed.End, Speaker: "owner"}}}}
		if kind == "agreement" {
			change.Metadata.Count = &memory.AgreementCount{N: 1, Last: event.Time}
		}
		if _, err := f.engine.Memory.Apply(t.Context(), change, memory.Origin{Kind: "memory_policy", RunID: string(extraction)}); err != nil {
			t.Fatal(err)
		}
	}
	legacyUser("boundary", "boundary-photos-files", "Photos 파일은 지우지 마", "Photos 파일은 지우지 마")
	legacyUser("agreement", "agreement-raw-json", "Raw JSON is never shown on screen.", "화면에 원시 JSON 보이지 마")
	legacyUser("preference", "preference-tables", "The owner prefers answers laid out as tables.", "표로 답해줘")
	f.adopt(t, "preference", "preference-go-tests", "workspace", "The project prefers standard library tests.", "테스트는 표준 라이브러리로")
	if _, err := f.engine.UpdateMemory(t.Context(), memory.Change{Key: memory.Key{Scope: "user", ID: "personal-note"},
		RequestID: "personal-note", Content: "The owner's private schedule."}); err != nil {
		t.Fatal(err)
	}
	agent := f.memoryRun(t, func(r *core.Request) { r.AgentClient = true })
	b := agent.bundles[0]
	if b.Caller != "agent" || !slices.Equal(agent.loaded(), []string{"agreement-raw-json", "boundary-photos-files", "preference-go-tests"}) ||
		excludedFor(b.Excluded, "preference-tables") != "caller" || excludedFor(agent.projection.Excluded, "personal-note") != "caller" ||
		strings.Contains(agent.system, "private schedule") {
		t.Fatalf("agent client bundle: %+v %v %+v", b, agent.loaded(), agent.projection)
	}
	asking := f.memoryRun(t, func(r *core.Request) { r.AgentClient, r.MemoryTypes = true, []string{"preference"} })
	if got := asking.loaded(); !slices.Equal(got, []string{"preference-go-tests"}) ||
		excludedFor(asking.bundles[0].Excluded, "preference-tables") != "caller" {
		t.Fatalf("an agent client's types widened its scope: %v %+v", got, asking.bundles[0])
	}
	owner := f.memoryRun(t, func(*core.Request) {})
	if got := owner.loaded(); len(got) != 4 || !strings.Contains(owner.system, "private schedule") {
		t.Fatalf("owner loaded %v", got)
	}
}

func TestMemoryBundleOverdueFacts(t *testing.T) {
	startPDFReader(t)
	f := newBundleFixture(t)
	f.adopt(t, "fact", "fact-deploy-command", "workspace", "The deploy command is make release.", "배포 명령은 make release야")
	fileFact := func(path string, data []byte, read, name, content, quote string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(f.workspace, path), data, 0600); err != nil {
			t.Fatal(err)
		}
		run, _ := f.said(t, "read "+read, nil)
		result := runEvent(t, f.engine, run, func(e core.Event) bool { return e.Message != nil && e.Message.Role == provider.ToolRole })
		expectStatus(t, f.decide(t, proposed("add", "fact", name, "workspace", "observed", content,
			pointAt(run, result, quote))), "adopted", "")
	}
	fileFact("build.txt", []byte("Tests need CGO_ENABLED=0 to run."), "build.txt", "fact-tests-cgo", "Tests need CGO_ENABLED=0.", "CGO_ENABLED=0")
	fileFact("port.txt", []byte("The service port is 8080."), "port.txt", "fact-service-port", "The service port is 8080.", "8080")
	pages := make([]string, 22)
	for i := range pages {
		pages[i] = fmt.Sprintf("Page %d", i+1)
	}
	pages[21] = "The release build uses Go 1.27."
	fileFact("manual.pdf", pdfPages(pages...), "manual.pdf pages 22", "fact-release-go", "The release build uses Go 1.27.", "Go 1.27")
	agentRun, _ := f.said(t, "agent says: The cache lives in /tmp/cache.", nil)
	reply := runEvent(t, f.engine, agentRun, func(e core.Event) bool { return e.Message != nil && e.Message.Role == provider.Assistant })
	expectStatus(t, f.decide(t, proposed("add", "fact", "fact-cache-dir", "workspace", "observed",
		"The cache lives in /tmp/cache.", pointAt(agentRun, reply, "/tmp/cache"))), "adopted", "")

	aboutFacts := func(r *core.Request) { r.MemoryQuery = "deploy tests service port cache release build" }
	fresh := f.memoryRun(t, aboutFacts)
	if len(fresh.projection.Entries) != 5 {
		t.Fatalf("facts before their review date: %+v", fresh.projection)
	}
	if err := os.WriteFile(filepath.Join(f.workspace, "port.txt"), []byte("The service port is 9090."), 0600); err != nil {
		t.Fatal(err)
	}
	f.offset.Store(int64(memory.FactReviewInterval + 24*time.Hour))
	due := f.memoryRun(t, aboutFacts)
	kept := map[string]memory.Entry{}
	for _, entry := range due.projection.Entries {
		kept[entry.ID] = entry
	}
	said, ok := kept["fact-deploy-command"]
	if !ok || said.SaidDaysAgo == nil || *said.SaidDaysAgo != 91 || !strings.Contains(due.system, `"said_days_ago":91`) {
		t.Fatalf("the owner's fact lost its age: %+v", said)
	}
	for _, id := range []string{"fact-tests-cgo", "fact-release-go"} {
		if _, ok := kept[id]; !ok || kept[id].SaidDaysAgo != nil {
			t.Fatalf("%s, which its file still holds, left recall: %+v", id, due.projection.Excluded)
		}
	}
	for _, id := range []string{"fact-service-port", "fact-cache-dir"} {
		if _, ok := kept[id]; ok || excludedFor(due.projection.Excluded, id) != "review_due" {
			t.Fatalf("%s stayed past its review date: %+v", id, due.projection.Excluded)
		}
	}
}

func TestMemoryBundleRunsWithoutMemoryAreUnchanged(t *testing.T) {
	f := newBundleFixture(t)
	f.adopt(t, "boundary", "boundary-photos-files", "user", "Photos 파일은 지우지 마", "Photos 파일은 지우지 마")
	plain := viewRun(t, f.engine, f.submit(t, func(r *core.Request) { r.Prompt = "continue" }).ID)
	if len(plain.bundles) != 0 || plain.projection != nil || strings.Contains(plain.system, memory.BundleHeader) ||
		strings.Contains(plain.system, "Memory references") {
		t.Fatalf("a run without memory loaded some: %+v\n%s", plain.bundles, plain.system)
	}
	empty := newBundleFixture(t)
	view := empty.memoryRun(t, func(*core.Request) {})
	if b := view.bundles[0]; len(b.Entries) != 0 || b.Bytes != 0 || strings.Contains(view.system, memory.BundleHeader) ||
		!strings.Contains(view.system, "\n\nMemory references") {
		t.Fatalf("an empty bundle changed the prompt: %+v", b)
	}
	if _, err := core.ParseRequest(core.Request{RequestID: "types", Provider: provider.OpenAI, Auth: provider.APIKey, Model: "fixture",
		Prompt: "work", Mode: "work", Workspace: f.workspace, MemoryTypes: []string{"boundary"}}); err == nil {
		t.Fatal("memory_types without a memory scope was accepted")
	}
}
