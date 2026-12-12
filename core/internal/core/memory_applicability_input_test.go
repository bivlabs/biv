package core_test

import (
	"context"
	"crypto/sha256"
	"encoding/base32"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
)

const commonFixtureText = "The owner prefers exact evidence references in completion reports."

type commonRuntimeFixture struct {
	engine *core.Engine
	config core.Config
	key    memory.ControlKey
	access core.MemoryApplicabilityAccess
	mu     sync.Mutex
	inputs map[string]provider.Input
	offset atomic.Int64
}

func newCommonRuntimeFixture(t *testing.T, decorate ...func(backend) provider.Backend) *commonRuntimeFixture {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	f := &commonRuntimeFixture{inputs: map[string]provider.Input{}}
	adapter := backend{func(_ context.Context, input provider.Input) (provider.Turn, error) {
		input.Messages = slices.Clone(input.Messages)
		f.mu.Lock()
		f.inputs[input.RunID] = input
		f.mu.Unlock()
		return provider.Turn{Text: "The requested fixture work is complete."}, nil
	}}
	var selected provider.Backend = adapter
	if len(decorate) != 0 {
		selected = decorate[0](adapter)
	}
	var err error
	f.config = core.Config{Directory: t.TempDir(), Credentials: credentials{}, Control: goalFixtureAuthority(t), PolicyRaceExitDelay: new(time.Duration), Clock: func() time.Time { return time.Now().Add(time.Duration(f.offset.Load())) }, Backends: map[provider.Name]provider.Backend{provider.OpenAI: selected}}
	f.engine, err = newTestEngine(t, t.Context(), f.config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if f.engine != nil {
			if err := f.engine.Close(); err != nil {
				t.Error(err)
			}
		}
	})
	manager := request(t)
	manager.RequestID, manager.MemoryScope = "manage", "user"
	run := f.submit(t, manager)
	f.key = memory.ControlKey{Workspace: run.Request.Workspace, SessionID: string(run.SessionID)}
	f.access = core.MemoryApplicabilityAccess{Owner: true, Principal: "fixture-owner", CanChange: true,
		Run: func(core.RunID) bool { return true }, Key: func(memory.Key) bool { return true }, Source: func(memory.Source) bool { return true },
		Commit: func(_ context.Context, write func() error) error { return write() }}
	f.seed(t, "alpha", "preference", commonFixtureText)
	f.seed(t, "bravo", "preference", commonFixtureText)
	return f
}

func (f *commonRuntimeFixture) submit(t *testing.T, input core.Request) core.Run {
	t.Helper()
	run, err := f.engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if done := completed(t, f.engine, run.ID); done.State != core.Completed {
		t.Fatalf("fixture work failed: %s", done.Error)
	}
	return run
}
func (f *commonRuntimeFixture) input(t *testing.T, id core.RunID) provider.Input {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	input, ok := f.inputs[string(id)]
	if !ok {
		t.Fatal("no actual model input")
	}
	return input
}
func (f *commonRuntimeFixture) item(t *testing.T) core.MemoryApplicabilityItem {
	t.Helper()
	view, err := f.engine.ListMemoryApplicability(t.Context(), core.MemoryApplicabilityQuery{ControlKey: f.key}, f.access)
	if err != nil || len(view.Items) != 1 {
		t.Fatalf("missing common preview: %+v %v", view, err)
	}
	return view.Items[0]
}
func (f *commonRuntimeFixture) apply(t *testing.T, action, id string) {
	t.Helper()
	item := f.item(t)
	_, err := f.engine.ChangeMemoryApplicability(t.Context(), core.MemoryApplicabilityChange{Version: 1, ControlKey: f.key, ID: item.ID, ExpectedRevision: item.Revision,
		Digest: item.Digest, Token: item.Token, Action: action, RequestID: id, OwnerInput: &struct{}{}}, f.access)
	if err != nil {
		t.Fatal(err)
	}
}

func TestCommonMemoryOnlyConfirmedTextReachesActualGeneration(t *testing.T) {
	f := newCommonRuntimeFixture(t)
	input := request(t)
	input.RequestID, input.MemoryScope = "unanswered", "user"
	pending := f.submit(t, input)
	if strings.Contains(f.input(t, pending.ID).System, commonFixtureText) {
		t.Fatal("unanswered candidate reached a model")
	}
	f.apply(t, "confirm", "confirm")
	input.RequestID = "confirmed"
	active := f.submit(t, input)
	actual := f.input(t, active.ID)
	if !strings.Contains(actual.System, commonFixtureText) || !strings.Contains(actual.System, "Common memory") {
		t.Fatal("confirmed held preference did not reach actual generation")
	}
	for _, private := range []string{"Original private detail", f.item(t).ID, "preference-references", "extract-alpha", "project_count", "quote_sha256"} {
		if strings.Contains(actual.System, private) {
			t.Fatalf("common block exposed original metadata: %s", private)
		}
	}
	_, events, _, err := f.engine.Snapshot(active.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	observed := false
	for _, event := range events {
		if event.Kind == "model_request" && event.ModelRequest != nil {
			observed = true
			if event.ModelRequest.CommonMemorySHA256 == "" || event.ModelRequest.SystemSHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(actual.System))) {
				t.Fatalf("actual generation observation differs: %+v", event.ModelRequest)
			}
		}
		if event.Prefix != nil || event.Bundle != nil || event.Checkpoint != nil || event.Memory != nil {
			data, err := json.Marshal(event)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(data), commonFixtureText) || strings.Contains(string(data), f.item(t).ID) {
				t.Fatalf("transient common data was persisted in %s", event.Kind)
			}
		}
	}
	if !observed {
		t.Fatal("generation observation missing")
	}
	snapshot, err := f.engine.Memory.Search(memory.Query{Scope: "user"})
	if err != nil || len(snapshot.Entries) != 0 || len(snapshot.Excluded) != 0 {
		t.Fatalf("applicability leaked into ordinary search: %+v %v", snapshot, err)
	}
	f.apply(t, "withdraw", "withdraw")
	input.RequestID = "withdrawn"
	withdrawn := f.submit(t, input)
	if strings.Contains(f.input(t, withdrawn.ID).System, commonFixtureText) {
		t.Fatal("withdrawn common reference reached a model")
	}
}

func TestCommonMemoryDismissedAndReceiverPolicyStaySeparate(t *testing.T) {
	f := newCommonRuntimeFixture(t)
	f.apply(t, "dismiss", "dismiss")
	input := request(t)
	input.RequestID, input.MemoryScope = "dismissed", "all"
	run := f.submit(t, input)
	if strings.Contains(f.input(t, run.ID).System, commonFixtureText) {
		t.Fatal("dismissed candidate reached a model")
	}
	view, err := f.engine.ListMemoryApplicability(t.Context(), core.MemoryApplicabilityQuery{ControlKey: f.key, ID: f.item(t).ID}, f.access)
	if err != nil || len(view.Items) != 1 {
		t.Fatal(err)
	}
	item := view.Items[0]
	_, err = f.engine.ChangeMemoryApplicability(t.Context(), core.MemoryApplicabilityChange{Version: 1, ControlKey: f.key, ID: item.ID, ExpectedRevision: item.Revision, Digest: item.Digest, Token: item.Token, Action: "confirm", RequestID: "reviewed", OwnerInput: &struct{}{}}, f.access)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, scope string
		types       []string
		agent       bool
		want        bool
	}{
		{"owner", "user", nil, false, true}, {"all", "all", nil, false, true}, {"local", "workspace", nil, false, false},
		{"no-scope", "", nil, false, false}, {"filtered", "user", []string{"boundary"}, false, false}, {"agent", "user", nil, true, false},
	} {
		input := request(t)
		input.RequestID, input.MemoryScope, input.MemoryTypes, input.AgentClient = test.name, test.scope, test.types, test.agent
		run := f.submit(t, input)
		if strings.Contains(f.input(t, run.ID).System, commonFixtureText) != test.want {
			t.Fatalf("receiver %s violated its existing type/scope/caller policy", test.name)
		}
	}
	input = request(t)
	input.RequestID, input.MemoryScope = "receiver", "user"
	receiver := f.submit(t, input)
	key := memory.ControlKey{Workspace: input.Workspace, SessionID: string(receiver.SessionID)}
	off, err := f.engine.ChangeMemoryControl(t.Context(), memory.ControlChange{ControlKey: key, RequestID: "off", Mode: memory.MemoryOff}, core.MemoryControlAccess{User: true})
	if err != nil {
		t.Fatal(err)
	}
	input.RequestID, input.SessionID = "receiver-off", receiver.SessionID
	run = f.submit(t, input)
	if strings.Contains(f.input(t, run.ID).System, commonFixtureText) || f.item(t).State != "active" {
		t.Fatal("receiver off either leaked common memory or revoked its source consent")
	}
	if _, err := f.engine.ChangeMemoryControl(t.Context(), memory.ControlChange{ControlKey: key, RequestID: "on", ExpectedRevision: off.Revision, Mode: memory.MemoryOn}, core.MemoryControlAccess{User: true}); err != nil {
		t.Fatal(err)
	}
	input.RequestID = "receiver-on"
	run = f.submit(t, input)
	if !strings.Contains(f.input(t, run.ID).System, commonFixtureText) {
		t.Fatal("receiver on did not restore still-valid consent")
	}
}

func TestCommonMemoryIsCountedInTheGenerationBudget(t *testing.T) {
	var counted string
	f := newCommonRuntimeFixture(t, func(record backend) provider.Backend {
		return countingBackend{kind: provider.ProviderCount,
			compactBackend: compactBackend{backend: record},
			count: func(_ context.Context, input provider.Input) (provider.TokenCount, error) {
				counted = input.System
				count := int64(0)
				if strings.Contains(input.System, commonFixtureText) {
					count = 21
				}
				return provider.TokenCount{InputTokens: count, Kind: provider.ProviderCount, Source: "fixture"}, nil
			}}
	})
	f.apply(t, "confirm", "confirm")
	input := request(t)
	input.RequestID, input.MemoryScope = "budget", "user"
	input.ContextWindowTokens, input.ContextMarginTokens = 130, 10
	run, err := f.engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	finished := completed(t, f.engine, run.ID)
	f.mu.Lock()
	_, called := f.inputs[string(run.ID)]
	f.mu.Unlock()
	if finished.State != core.Failed || called || !strings.Contains(counted, commonFixtureText) {
		t.Fatalf("common references bypassed actual generation budget: state=%s called=%t counted=%q", finished.State, called, counted)
	}
}

func TestCommonMemoryStaysOutOfNativeCompactionAndDurablePrefix(t *testing.T) {
	var target string
	generated, compactions := 0, 0
	f := newCommonRuntimeFixture(t, func(record backend) provider.Backend {
		return compactBackend{
			backend: backend{func(ctx context.Context, input provider.Input) (provider.Turn, error) {
				ordinary, err := record.complete(ctx, input)
				if err != nil {
					return ordinary, err
				}
				if input.Messages[len(input.Messages)-1].Content == "exercise native compaction" {
					target = input.RunID
				}
				if input.RunID != target {
					return ordinary, nil
				}
				generated++
				if !strings.Contains(input.System, commonFixtureText) {
					return provider.Turn{}, fmt.Errorf("generation lost approved common reference")
				}
				if generated == 1 {
					tokens, output := int64(100), int64(1)
					return provider.Turn{Usage: provider.Usage{Known: true, Normalized: &provider.TokenUsage{TotalInputTokens: &tokens, OutputTokens: &output}}, ToolCalls: []provider.ToolCall{{ID: "read-once", Name: "read_file", Arguments: json.RawMessage(`{"path":"note.txt"}`)}}}, nil
				}
				return ordinary, nil
			}},
			compact: func(_ context.Context, input provider.Input) (provider.Compacted, error) {
				compactions++
				if strings.Contains(input.System, commonFixtureText) || strings.Contains(input.System, "Common memory") {
					return provider.Compacted{}, fmt.Errorf("transient common reference entered native compaction")
				}
				return provider.Compacted{Messages: []provider.Message{{Role: provider.User, Content: "Summary of the original fixture conversation."}}}, nil
			},
		}
	})
	f.apply(t, "confirm", "confirm")
	input := request(t)
	input.RequestID, input.MemoryScope, input.Prompt = "compact", "user", "exercise native compaction"
	input.CompactAtTokens = 2
	if err := os.WriteFile(filepath.Join(input.Workspace, "note.txt"), []byte("durable result"), 0600); err != nil {
		t.Fatal(err)
	}
	run := f.submit(t, input)
	if generated != 2 || compactions != 1 {
		t.Fatalf("transient input forced extra compaction or lost tool round: generation=%d compaction=%d", generated, compactions)
	}
	_, events, _, err := f.engine.Snapshot(run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var digest string
	for _, event := range events {
		if event.Kind == "model_request" && event.ModelRequest != nil {
			if digest != "" && digest != event.ModelRequest.CommonMemorySHA256 {
				t.Fatal("compaction changed unchanged common membership")
			}
			digest = event.ModelRequest.CommonMemorySHA256
		}
		if event.Kind == "compaction_started" && event.ModelRequest != nil && event.ModelRequest.CommonMemorySHA256 != "" {
			t.Fatal("compaction established a generation common digest")
		}
		if event.Prefix != nil || event.Checkpoint != nil {
			data, err := json.Marshal(event)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(data), commonFixtureText) {
				t.Fatalf("transient text persisted in %s", event.Kind)
			}
		}
	}
	if digest == "" {
		t.Fatal("generation common digest missing")
	}
}

func (f *commonRuntimeFixture) seed(t *testing.T, id, kind, text string) (memory.Entry, core.Run) {
	t.Helper()
	input := request(t)
	input.RequestID, input.MemoryScope, input.Prompt, input.OwnerInput = id, "all", text, &core.OwnerInput{}
	source := f.submit(t, input)
	_, events, _, err := f.engine.Snapshot(source.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if event.Message == nil || event.Message.Role != provider.User {
			continue
		}
		data, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		hash := sha256.Sum256([]byte(id))
		identity := strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(hash[:]))
		meta := &memory.Metadata{V: 1, Type: kind, UID: "m-" + identity[:20], Project: "p-" + identity[:16], Kind: "explicit", State: "active", Reason: "Original direct owner observation", Detail: "Original private detail must not cross projects.",
			Sources: []memory.Source{{Workspace: input.Workspace, RunID: string(source.ID), Sequence: event.Sequence, SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), Quote: input.Prompt, End: len([]rune(input.Prompt)), Speaker: "owner"}}}
		if kind == "preference" {
			meta.Kind, meta.State = "inferred", "held"
			meta.Presumption = &memory.Presumption{Sessions: []string{string(source.SessionID)}}
		}
		if kind == "lesson" {
			meta.Kind, meta.State, meta.Subject, meta.Side = "observed", "held", "self", "improve"
			meta.Self = &memory.Self{Units: []string{string(source.SessionID)}}
			meta.Sources[0].Evidence = "owner"
		}
		entry, err := f.engine.Memory.Apply(t.Context(), memory.Change{Key: memory.Key{Scope: "workspace", Workspace: input.Workspace, ID: kind + "-references"}, RequestID: id, Content: text, Metadata: meta}, memory.Origin{Kind: "memory_policy", RunID: "extract-" + id})
		if err != nil {
			t.Fatal(err)
		}
		return entry, source
	}
	t.Fatal("original owner event missing")
	return memory.Entry{}, core.Run{}
}

func (f *commonRuntimeFixture) decideItem(t *testing.T, key memory.ControlKey, item core.MemoryApplicabilityItem, action, id string) {
	t.Helper()
	_, err := f.engine.ChangeMemoryApplicability(t.Context(), core.MemoryApplicabilityChange{Version: 1, ControlKey: key, ID: item.ID, ExpectedRevision: item.Revision,
		Digest: item.Digest, Token: item.Token, Action: action, RequestID: id, OwnerInput: &struct{}{}}, f.access)
	if err != nil {
		t.Fatal(err)
	}
}

func TestCommonMemorySourceControlAndExpiryStopActualInput(t *testing.T) {
	for _, change := range []string{"source-off-on", "expiry"} {
		t.Run(change, func(t *testing.T) {
			f := newCommonRuntimeFixture(t)
			snapshot, err := f.engine.Memory.ApplicabilitySnapshot()
			if err != nil {
				t.Fatal(err)
			}
			entry := snapshot.Entries[0]
			if change == "expiry" {
				meta := entry.Metadata.Clone()
				deadline := time.Now().Add(time.Hour)
				meta.ExpiresAt = &deadline
				entry, err = f.engine.Memory.Apply(t.Context(), memory.Change{Key: entry.Key, RequestID: "deadline", ExpectedRevision: entry.Revision, Content: entry.Content, Metadata: meta}, memory.Origin{Kind: "memory_policy", RunID: "extract-deadline"})
				if err != nil {
					t.Fatal(err)
				}
			}
			f.apply(t, "confirm", "consent")
			input := request(t)
			input.RequestID, input.MemoryScope = "before", "user"
			run := f.submit(t, input)
			if !strings.Contains(f.input(t, run.ID).System, commonFixtureText) {
				t.Fatal("valid common text missing")
			}
			if change == "source-off-on" {
				source, _, err := f.engine.Status(core.RunID(entry.Metadata.Sources[0].RunID))
				if err != nil {
					t.Fatal(err)
				}
				key := memory.ControlKey{Workspace: source.Request.Workspace, SessionID: string(source.SessionID)}
				off, err := f.engine.ChangeMemoryControl(t.Context(), memory.ControlChange{ControlKey: key, RequestID: "off", Mode: memory.MemoryOff}, core.MemoryControlAccess{User: true, Workspace: true})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.engine.ChangeMemoryControl(t.Context(), memory.ControlChange{ControlKey: key, RequestID: "on", ExpectedRevision: off.Revision, Mode: memory.MemoryOn}, core.MemoryControlAccess{User: true, Workspace: true}); err != nil {
					t.Fatal(err)
				}
			} else {
				f.offset.Store(int64(2 * time.Hour))
			}
			input.RequestID = "after"
			run = f.submit(t, input)
			if strings.Contains(f.input(t, run.ID).System, commonFixtureText) || f.item(t).State != "held" {
				t.Fatal("invalid original source still reached actual generation")
			}
		})
	}
}

func TestCommonMemoryGoalAndChildReceiversKeepTheirExistingTypes(t *testing.T) {
	childSeen := make(chan struct{})
	var seen sync.Once
	var parentID string
	f := newCommonRuntimeFixture(t, func(record backend) provider.Backend {
		return backend{func(ctx context.Context, input provider.Input) (provider.Turn, error) {
			ordinary, err := record.complete(ctx, input)
			if err != nil {
				return ordinary, err
			}
			last := input.Messages[len(input.Messages)-1]
			if last.Role == provider.User && last.Content == "common-child" {
				seen.Do(func() { close(childSeen) })
				return ordinary, nil
			}
			if last.Role == provider.User && last.Content == "common-parent" {
				parentID = input.RunID
				return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "spawn-common", Name: "task_spawn", Arguments: json.RawMessage(`{"request_id":"child","prompt":"common-child","mode":"plan","max_turns":1,"max_tokens":100,"timeout_seconds":10}`)}}}, nil
			}
			if input.RunID == parentID {
				select {
				case <-childSeen:
				case <-ctx.Done():
					return provider.Turn{}, ctx.Err()
				}
			}
			return ordinary, nil
		}}
	})
	f.apply(t, "confirm", "preference")
	selfText := "This agent should inspect original evidence before editing."
	f.seed(t, "self-alpha", "lesson", selfText)
	f.seed(t, "self-bravo", "lesson", selfText)
	view, err := f.engine.ListMemoryApplicability(t.Context(), core.MemoryApplicabilityQuery{ControlKey: f.key}, f.access)
	if err != nil {
		t.Fatal(err)
	}
	selfConfirmed := false
	for _, item := range view.Items {
		if item.Type == "lesson" {
			f.decideItem(t, f.key, item, "confirm", "self")
			selfConfirmed = true
		}
	}
	if !selfConfirmed {
		t.Fatal("self candidate missing")
	}
	commitments := map[string]string{"boundary": "Keep private credentials out of public reports.", "agreement": "State the evidence behind completed work."}
	for _, kind := range []string{"boundary", "agreement"} {
		entry, source := f.seed(t, kind, kind, commitments[kind])
		key := memory.ControlKey{Workspace: entry.Workspace, SessionID: string(source.SessionID)}
		view, err := f.engine.ListMemoryApplicability(t.Context(), core.MemoryApplicabilityQuery{ControlKey: key, LocalUID: entry.Metadata.UID, LocalRevision: entry.Revision}, f.access)
		if err != nil || len(view.Items) != 1 {
			t.Fatalf("declaration preview: %+v %v", view, err)
		}
		f.decideItem(t, key, view.Items[0], "declare", kind)
	}
	assertTypes := func(id core.RunID, owner bool) {
		t.Helper()
		input := f.input(t, id)
		for kind, text := range commitments {
			if !strings.Contains(input.System, text) {
				t.Fatalf("receiver lost common %s", kind)
			}
		}
		for _, text := range []string{commonFixtureText, selfText} {
			if strings.Contains(input.System, text) != owner {
				t.Fatalf("receiver widened or dropped common preference/self: owner=%t text=%q", owner, text)
			}
		}
	}
	for _, agent := range []bool{false, true} {
		input := request(t)
		input.RequestID, input.MemoryScope, input.AgentClient = fmt.Sprintf("ordinary-%t", agent), "user", agent
		run := f.submit(t, input)
		assertTypes(run.ID, !agent)
	}
	parent := request(t)
	parent.RequestID, parent.Prompt, parent.MemoryScope, parent.MaxTasks, parent.MaxTurns = "parent", "common-parent", "user", 1, 4
	run := f.submit(t, parent)
	assertTypes(run.ID, true)
	children := 0
	for _, child := range f.engine.List() {
		if child.ParentRunID == run.ID {
			children++
			if completed(t, f.engine, child.ID).State != core.Completed {
				t.Fatal("child did not complete")
			}
			assertTypes(child.ID, false)
			if child.TaskRequest == nil || len(child.TaskRequest.MemoryRecords) != 0 {
				t.Fatal("family IDs were synthesized as explicit note briefings")
			}
		}
	}
	if children != 1 {
		t.Fatalf("expected actual child, got %d", children)
	}
	if err := f.engine.StartGoals(filepath.Join(t.TempDir(), "core.sock")); err != nil {
		t.Fatal(err)
	}
	goalWorkspace := request(t).Workspace
	for _, agent := range []bool{false, true} {
		input := request(t)
		input.RequestID, input.Prompt, input.MemoryScope, input.AgentClient = fmt.Sprintf("goal-%t", agent), "hold-after-submit", "user", agent
		input.Workspace = goalWorkspace
		spec := goalSpec(t, f.engine, input)
		spec.RequestID = fmt.Sprintf("create-%t", agent)
		admitted, err := f.engine.CreateGoal(t.Context(), spec)
		if err != nil {
			t.Fatal(err)
		}
		changeGoal(t, f.engine, *admitted.Goal, "resume")
		goal := waitGoal(t, f.engine, admitted.GoalID, func(g core.Goal) bool { return g.State == core.GoalHeld })
		leads := 0
		for _, lead := range f.engine.List() {
			if lead.Request.Goal != nil && lead.Request.Goal.ID == goal.ID && lead.ParentRunID == "" {
				leads++
				if lead.State != core.Completed {
					t.Fatalf("goal lead failed: %s", lead.Error)
				}
				assertTypes(lead.ID, !agent)
			}
		}
		if leads != 1 {
			t.Fatalf("actual goal lead count=%d state=%+v", leads, goal.LastResult)
		}
	}
}

func (f *commonRuntimeFixture) restart(t *testing.T, configure func(*core.Config)) {
	t.Helper()
	if err := f.engine.Close(); err != nil {
		t.Fatal(err)
	}
	f.engine = nil
	if configure != nil {
		configure(&f.config)
	}
	var err error
	f.engine, err = newTestEngine(t, t.Context(), f.config)
	if err != nil {
		t.Fatal(err)
	}
}

func TestCommonMemoryRechecksQueuedAdmissionWithoutChangingTools(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	f := newCommonRuntimeFixture(t, func(record backend) provider.Backend {
		return backend{func(ctx context.Context, input provider.Input) (provider.Turn, error) {
			if input.Messages[len(input.Messages)-1].Content == "occupy-common-slot" {
				close(entered)
				select {
				case <-release:
				case <-ctx.Done():
					return provider.Turn{}, ctx.Err()
				}
			}
			return record.complete(ctx, input)
		}}
	})
	f.apply(t, "confirm", "consent")
	f.restart(t, func(config *core.Config) { config.ModelConcurrency = core.ModelConcurrency{Total: 1} })
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	blocker := request(t)
	blocker.RequestID, blocker.Prompt = "blocker", "occupy-common-slot"
	blocked, err := f.engine.Submit(ctx, blocker)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	input := request(t)
	input.RequestID, input.Prompt, input.MemoryScope = "queued", "Current request keeps its ordinary wording.", "user"
	waiting, err := f.engine.Submit(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if err := modelWaitEvent(ctx, f.engine, waiting.ID); err != nil {
		t.Fatal(err)
	}
	f.apply(t, "withdraw", "withdraw")
	close(release)
	completed(t, f.engine, blocked.ID)
	if done := completed(t, f.engine, waiting.ID); done.State != core.Completed {
		t.Fatalf("queued work failed: %s", done.Error)
	}
	actual := f.input(t, waiting.ID)
	if strings.Contains(actual.System, commonFixtureText) {
		t.Fatal("withdrawal while queued did not reach actual admission")
	}
	if waiting.Request.AllowExec || waiting.Request.AllowWrite || waiting.Request.AllowMemoryWrite {
		t.Fatal("common consent widened execution grants")
	}
	for _, tool := range actual.Tools {
		if tool.Name == "run_command" || tool.Name == "write_file" || tool.Name == "memory_update" {
			t.Fatalf("common consent added tool %s", tool.Name)
		}
	}
	if actual.Messages[len(actual.Messages)-1].Content != input.Prompt {
		t.Fatal("common withdrawal removed ordinary user words")
	}
}

func TestCommonMemoryRetryKeepsAttemptBudgetAcrossRebuild(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	var first provider.Input
	f := newCommonRuntimeFixture(t, func(record backend) provider.Backend {
		return backend{func(ctx context.Context, input provider.Input) (provider.Turn, error) {
			if input.Messages[len(input.Messages)-1].Content == "retry-common" && calls.Add(1) == 1 {
				first = input
				close(entered)
				select {
				case <-release:
				case <-ctx.Done():
					return provider.Turn{}, ctx.Err()
				}
				return provider.Turn{}, &provider.HTTPError{Status: 503, Code: "server_is_overloaded", HasRetryAfter: true, RetryAfter: time.Millisecond}
			}
			return record.complete(ctx, input)
		}}
	})
	f.apply(t, "confirm", "consent")
	input := request(t)
	input.RequestID, input.Prompt, input.MemoryScope, input.MaxRetries = "retry", "retry-common", "user", 1
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	run, err := f.engine.Submit(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	f.apply(t, "withdraw", "withdraw")
	close(release)
	if done := completed(t, f.engine, run.ID); done.State != core.Completed {
		t.Fatalf("retry failed after common rebuild: %s", done.Error)
	}
	actual := f.input(t, run.ID)
	beforeTools, err := json.Marshal(first.Tools)
	if err != nil {
		t.Fatal(err)
	}
	afterTools, err := json.Marshal(actual.Tools)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(first.System, commonFixtureText) || strings.Contains(actual.System, commonFixtureText) || string(beforeTools) != string(afterTools) || calls.Load() != 2 {
		t.Fatal("retry lost common revalidation or changed tool authority")
	}
	_, events, _, err := f.engine.Snapshot(run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var attempts []int
	for _, event := range events {
		if event.Kind == "model_request" {
			attempts = append(attempts, event.ModelRequest.Attempt)
		}
	}
	if !slices.Equal(attempts, []int{1, 2}) {
		t.Fatalf("common rebuild reset generation retry budget: %v", attempts)
	}
}

func TestCommonMemoryStaysOutOfExtractionAndGoalReflection(t *testing.T) {
	f := newCommonRuntimeFixture(t, func(record backend) provider.Backend {
		return backend{func(ctx context.Context, input provider.Input) (provider.Turn, error) {
			ordinary, err := record.complete(ctx, input)
			if err != nil {
				return ordinary, err
			}
			last := input.Messages[len(input.Messages)-1].Content
			if last == "common-extract" || last == "aar-fixture" {
				return provider.Turn{Text: `{"version":2,"changes":[]}`}, nil
			}
			return ordinary, nil
		}}
	})
	f.apply(t, "confirm", "consent")
	snapshot, err := f.engine.Memory.ApplicabilitySnapshot()
	if err != nil {
		t.Fatal(err)
	}
	entry := snapshot.Entries[0]
	source := entry.Metadata.Sources[0]
	original, _, err := f.engine.Status(core.RunID(source.RunID))
	if err != nil {
		t.Fatal(err)
	}
	input := request(t)
	input.RequestID, input.Workspace, input.Prompt, input.Mode, input.MaxTurns = "extract", entry.Workspace, "common-extract", "plan", 1
	input.MemoryExtraction = &core.MemoryExtraction{SessionID: original.SessionID, Sources: []core.MemoryEventReference{{RunID: original.ID, Sequence: source.Sequence}}}
	extracted := f.submit(t, input)
	actual := f.input(t, extracted.ID)
	if strings.Contains(actual.System, commonFixtureText) || len(actual.Tools) != 0 {
		t.Fatal("automatic common memory entered typed extraction")
	}
	root, err := os.MkdirTemp("/private/tmp", "pp-common-aar-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	listener, cleanup, err := server.Listen(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	ready, finished := make(chan struct{}), make(chan error, 1)
	service := server.Server{Engine: f.engine, Control: f.config.Control}
	go func() { finished <- service.Serve(ctx, listener, func() error { close(ready); return nil }) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-finished:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("fixture server did not stop")
		}
		if err := cleanup(); err != nil {
			t.Error(err)
		}
	})
	select {
	case <-ready:
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
	if _, err := f.engine.Roster.SetSlots(t.Context(), []modelroster.Slot{{Name: "review", Primary: modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "fixture"}, SwitchAt: 20, StopAt: 3}}); err != nil {
		t.Fatal(err)
	}
	input = request(t)
	input.RequestID, input.Prompt, input.MemoryScope = "goal-reflect", "aar-active", "user"
	spec := goalSpec(t, f.engine, input)
	spec.Grants.MemoryWrite = true
	spec.ModelSlots = []string{"review"}
	admitted, err := f.engine.CreateGoal(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	changeGoal(t, f.engine, *admitted.Goal, "resume")
	goal := waitGoal(t, f.engine, admitted.GoalID, func(goal core.Goal) bool { return goal.State == core.GoalHeld })
	if goal.Memory == nil || goal.Memory.ReflectionRunID == "" {
		t.Fatalf("AAR did not run: %+v", goal.LastResult)
	}
	reflection, _, err := f.engine.Status(goal.Memory.ReflectionRunID)
	if err != nil {
		t.Fatal(err)
	}
	if reflection.State != core.Completed {
		t.Fatalf("AAR failed: %s", reflection.Error)
	}
	actual = f.input(t, reflection.ID)
	data, err := json.Marshal(actual.Messages)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(actual.System, commonFixtureText) || strings.Contains(string(data), commonFixtureText) || len(actual.Tools) != 0 || reflection.Request.MemoryScope != "" {
		t.Fatal("common decision reached automatic AAR input or target evidence")
	}
}

func TestCommonMemoryContinuationAndRestartDropChangedNativeHistory(t *testing.T) {
	f := newCommonRuntimeFixture(t, func(record backend) provider.Backend {
		return backend{func(ctx context.Context, input provider.Input) (provider.Turn, error) {
			ordinary, err := record.complete(ctx, input)
			if err != nil {
				return ordinary, err
			}
			if input.Messages[len(input.Messages)-1].Content == "native-history" {
				ordinary.Text = "The original native answer."
				ordinary.Native = &provider.NativeState{Provider: provider.OpenAI, Blocks: []json.RawMessage{json.RawMessage(`{"type":"reasoning","encrypted_content":"fixture-native-state"}`)}}
			}
			return ordinary, nil
		}}
	})
	f.apply(t, "confirm", "consent")
	input := request(t)
	input.RequestID, input.Prompt, input.MemoryScope = "first", "native-history", "user"
	first := f.submit(t, input)
	input.RequestID, input.Prompt, input.SessionID = "same", "unchanged applicability", first.SessionID
	same := f.submit(t, input)
	if !slices.ContainsFunc(f.input(t, same.ID).Messages, func(m provider.Message) bool { return m.Native != nil }) {
		t.Fatal("unchanged common set unnecessarily removed valid native history")
	}
	f.apply(t, "withdraw", "withdraw")
	f.restart(t, nil)
	input.RequestID, input.Prompt = "after-restart", "Preserve the ordinary continuation request."
	changed := f.submit(t, input)
	assertPortable := func(run core.Run) {
		t.Helper()
		actual := f.input(t, run.ID)
		if strings.Contains(actual.System, commonFixtureText) || slices.ContainsFunc(actual.Messages, func(m provider.Message) bool { return m.Native != nil }) {
			t.Fatal("changed common context resumed old native state")
		}
		for _, text := range []string{"native-history", "The original native answer."} {
			if !slices.ContainsFunc(actual.Messages, func(m provider.Message) bool { return m.Content == text }) {
				t.Fatalf("portable history lost %q", text)
			}
		}
		_, events, _, err := f.engine.Snapshot(run.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		drops := 0
		for _, event := range events {
			if event.Kind == "context_provider_state_dropped" && event.Checkpoint != nil && event.Checkpoint.Reason == "memory_applicability_changed" {
				drops++
			}
		}
		if drops != 1 {
			t.Fatalf("expected one changed-common reconstruction, got %d", drops)
		}
	}
	assertPortable(changed)
	cut := runEvent(t, f.engine, first.ID, func(e core.Event) bool { return e.Message != nil && e.Message.Role == provider.Assistant })
	fork := request(t)
	fork.Workspace, fork.RequestID, fork.Prompt, fork.MemoryScope = input.Workspace, "fork", "Continue from the original answer.", "user"
	fork.Fork = &core.ForkReference{RunID: first.ID, Sequence: cut.Sequence}
	assertPortable(f.submit(t, fork))
}

func TestCommonMemoryRebuildAfterCompactionKeepsOriginalRowsOnce(t *testing.T) {
	var f *commonRuntimeFixture
	var target string
	calls, compactions := 0, 0
	f = newCommonRuntimeFixture(t, func(record backend) provider.Backend {
		return compactBackend{
			backend: backend{func(ctx context.Context, input provider.Input) (provider.Turn, error) {
				ordinary, err := record.complete(ctx, input)
				if err != nil {
					return ordinary, err
				}
				if input.Messages[len(input.Messages)-1].Content == "Canonical input sources are ordinary user words here." {
					target = input.RunID
				}
				if input.RunID != target {
					return ordinary, nil
				}
				calls++
				if calls == 1 {
					tokens, output := int64(100), int64(1)
					return provider.Turn{Usage: provider.Usage{Known: true, Normalized: &provider.TokenUsage{TotalInputTokens: &tokens, OutputTokens: &output}}, ToolCalls: []provider.ToolCall{{ID: "read-once", Name: "read_file", Arguments: json.RawMessage(`{"path":"note.txt"}`)}}}, nil
				}
				return ordinary, nil
			}},
			compact: func(context.Context, provider.Input) (provider.Compacted, error) {
				compactions++
				f.apply(t, "withdraw", "withdraw-during-compaction")
				return provider.Compacted{Messages: []provider.Message{{Role: provider.User, Content: "Temporary native summary."}}}, nil
			},
		}
	})
	f.apply(t, "confirm", "consent")
	input := request(t)
	input.RequestID, input.MemoryScope, input.Prompt = "compaction-change", "user", "Canonical input sources are ordinary user words here."
	input.CompactAtTokens = 2
	if err := os.WriteFile(filepath.Join(input.Workspace, "note.txt"), []byte("one original tool result"), 0600); err != nil {
		t.Fatal(err)
	}
	run := f.submit(t, input)
	actual := f.input(t, run.ID)
	users, tools := 0, 0
	for _, message := range actual.Messages {
		if message.Role == provider.User {
			users++
			if message.Content != input.Prompt {
				t.Fatalf("rebuild retained generated reference or summary: %q", message.Content)
			}
		}
		if message.ToolCallID == "read-once" {
			tools++
		}
	}
	if calls != 2 || compactions != 1 || users != 1 || tools != 1 || strings.Contains(actual.System, commonFixtureText) {
		t.Fatalf("rebuild repeated or lost original rows: calls=%d compactions=%d users=%d tools=%d", calls, compactions, users, tools)
	}
}
