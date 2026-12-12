package core_test

import (
	"bytes"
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

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/store/recordlog"
)

type inboxFixture struct {
	engine   *core.Engine
	config   core.Config
	base     core.Request
	intent   intents.Reference
	runs     int
	unpinned bool
}

func newInboxFixture(t *testing.T) *inboxFixture {
	t.Helper()
	f := &inboxFixture{config: core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend{
			func(context.Context, provider.Input) (provider.Turn, error) {
				return provider.Turn{Text: "Done; ideas outside the task follow."}, nil
			}}}}}
	f.reopen(t)
	t.Cleanup(func() {
		if f.engine != nil {
			if err := f.engine.Close(); err != nil {
				t.Error(err)
			}
		}
	})
	f.base = request(t)
	record, err := f.engine.Intents.Apply(t.Context(), intents.Change{ID: "intent",
		Workspace: f.base.Workspace, RequestID: "create",
		Document: json.RawMessage(`{"version":1,"original":{"text":"Keep this task bounded"},"caller":{"kind":"human"}}`)})
	if err != nil {
		t.Fatal(err)
	}
	f.intent = record.Reference()
	return f
}

func (f *inboxFixture) reopen(t *testing.T) {
	t.Helper()
	if f.engine != nil {
		if err := f.engine.Close(); err != nil {
			t.Fatal(err)
		}
		f.engine = nil
	}
	engine, err := newTestEngine(t, t.Context(), f.config)
	if err != nil {
		t.Fatal(err)
	}
	f.engine = engine
}

func (f *inboxFixture) record(t *testing.T, items ...core.Proposal) core.Event {
	t.Helper()
	run, report := f.report(t, items...)
	recorded, err := f.engine.RecordProposals(t.Context(), run.ID, report)
	if err != nil {
		t.Fatal(err)
	}
	return recorded
}

func (f *inboxFixture) report(t *testing.T, items ...core.Proposal) (core.Run, core.ProposalReport) {
	t.Helper()
	f.runs++
	input := f.base
	input.RequestID = fmt.Sprintf("inbox-run-%d", f.runs)
	intent := f.intent
	if f.unpinned {
		intent = intents.Reference{}
	} else {
		input.Intent = &f.intent
	}
	run, err := f.engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	run = completed(t, f.engine, run.ID)
	_, events, _, err := f.engine.Snapshot(run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if event.Message != nil && event.Message.Role == provider.Assistant {
			data, err := json.Marshal(event)
			if err != nil {
				t.Fatal(err)
			}
			return run, core.ProposalReport{RequestID: "report", Intent: intent,
				SourceSequence: event.Sequence, SourceSHA256: fmt.Sprintf("%x", sha256.Sum256(data)), Items: items}
		}
	}
	t.Fatal("fixture produced no assistant event")
	return core.Run{}, core.ProposalReport{}
}

func (f *inboxFixture) inbox(t *testing.T) core.ProposalInbox {
	t.Helper()
	inbox, err := f.engine.ProposalInbox(t.Context(), f.base.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	return inbox
}

func proposalItem(id, title, detail string) core.Proposal {
	return core.Proposal{ID: id, Title: title, Detail: detail, Rationale: "It is outside the current task."}
}

func TestProposalInboxGroupsRepeatsWithAStableKey(t *testing.T) {
	f := newInboxFixture(t)
	first := f.record(t, proposalItem("retry", "Add retry to uploads",
		"Retry failed uploads with exponential backoff and jitter."))
	inbox := f.inbox(t)
	if len(inbox.Entries) != 1 || inbox.Entries[0].Count != 1 || inbox.Entries[0].State != core.ProposalRecorded {
		t.Fatalf("one recorded proposal did not make one entry: %+v", inbox)
	}
	key := inbox.Entries[0].Key
	data, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	if source := inbox.Entries[0].Sources[0]; source.Sequence != first.Sequence ||
		source.SHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) || source.ItemID != "retry" {
		t.Fatalf("source does not name the original event: %+v", source)
	}

	sameTitle := f.record(t, proposalItem("again", "add  RETRY to uploads!", "Mentioned once more in another run."))
	similar := f.record(t, proposalItem("auto", "Retry uploads automatically",
		"Retry failed uploads with exponential backoff and jitter."))
	other := f.record(t, proposalItem("docs", "Document the CLI flags", "Write a reference page for every command flag."))
	inbox = f.inbox(t)
	if len(inbox.Entries) != 2 {
		t.Fatalf("different proposals were merged or repeats kept apart: %+v", inbox.Entries)
	}
	newest, grouped := inbox.Entries[0], inbox.Entries[1]
	if newest.Count != 1 || newest.Title != "Document the CLI flags" || newest.Sources[0].RunID != other.RunID {
		t.Fatalf("the distinct proposal did not stay apart: %+v", newest)
	}
	if grouped.Key != key || grouped.Count != 3 || grouped.Title != "Retry uploads automatically" ||
		grouped.Content != "Retry failed uploads with exponential backoff and jitter." ||
		!grouped.FirstSeen.Equal(first.Time) || !grouped.LastSeen.Equal(similar.Time) {
		t.Fatalf("repeats did not group under the first key with the newest text: %+v", grouped)
	}
	for i, event := range []core.Event{first, sameTitle, similar} {
		if grouped.Sources[i].RunID != event.RunID || grouped.Sources[i].Sequence != event.Sequence {
			t.Fatalf("sources lost recording order: %+v", grouped.Sources)
		}
	}
}

func TestProposalWithoutAnAdmittedIntentIsRecordedAndGrouped(t *testing.T) {
	f := newInboxFixture(t)
	pinned := f.record(t, proposalItem("readme", "Add a folder README", "Explain the folder layout."))
	f.unpinned = true
	run, report := f.report(t, proposalItem("readme", "Folder README", "Explain the folder layout to newcomers."))
	claimed := report
	claimed.Intent = f.intent
	if _, err := f.engine.RecordProposals(t.Context(), run.ID, claimed); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("an intent was accepted for a run admitted without one: %v", err)
	}
	unpinned, err := f.engine.RecordProposals(t.Context(), run.ID, report)
	if err != nil {
		t.Fatal(err)
	}
	original, err := json.Marshal(unpinned)
	if err != nil {
		t.Fatal(err)
	}
	if pinned.Proposal.NoIntent || !unpinned.Proposal.NoIntent || bytes.Contains(original, []byte(`"intent"`)) ||
		!bytes.Contains(original, []byte(`"no_intent":true`)) {
		t.Fatalf("the record does not state plainly that no intent was pinned: %s", original)
	}
	f.reopen(t)
	repeated, err := f.engine.RecordProposals(t.Context(), run.ID, report)
	if err != nil {
		t.Fatal(err)
	}
	if replay, err := json.Marshal(repeated); err != nil || !bytes.Equal(original, replay) {
		t.Fatalf("an identical retry did not return the original receipt: %s %v", replay, err)
	}
	inbox := f.inbox(t)
	if len(inbox.Entries) != 1 || inbox.Entries[0].Count != 2 ||
		inbox.Entries[0].Sources[0].RunID != pinned.RunID || inbox.Entries[0].Sources[1].RunID != run.ID {
		t.Fatalf("the report without an intent was not grouped with the rest: %+v", inbox.Entries)
	}
}

func TestProposalInboxGroupsParaphrasedTitles(t *testing.T) {
	f := newInboxFixture(t)
	f.record(t, proposalItem("readme", "Add a folder README",
		"Create a README that explains the folder in a separate task."))
	f.record(t, proposalItem("tests", "Add tests", "Cover the upload retry path."),
		proposalItem("dark", "Dark theme", "Offer a dark color scheme."))
	keys := map[string]string{}
	for _, entry := range f.inbox(t).Entries {
		keys[entry.Title] = entry.Key
	}

	f.record(t, proposalItem("folder", "Folder README", "Explain what the folder holds."),
		proposalItem("parser", "Add tests for the parser", "Cover parser errors with table cases."),
		proposalItem("offline", "Offline mode", "Let the app work without a network."))
	entries := map[string]core.ProposalInboxEntry{}
	for _, entry := range f.inbox(t).Entries {
		entries[entry.Title] = entry
	}
	if len(entries) != 5 {
		t.Fatalf("want the README pair grouped and four other entries: %+v", entries)
	}
	if readme := entries["Folder README"]; readme.Count != 2 || readme.Key != keys["Add a folder README"] {
		t.Fatalf("a paraphrased title did not join the first group under its key: %+v", readme)
	}
	for title, key := range map[string]string{"Add tests": keys["Add tests"], "Dark theme": keys["Dark theme"],
		"Add tests for the parser": "", "Offline mode": ""} {
		entry, ok := entries[title]
		if !ok || entry.Count != 1 || (key != "" && entry.Key != key) {
			t.Fatalf("%q was grouped or changed key: %+v", title, entries)
		}
	}
}

func TestProposalInboxStateChanges(t *testing.T) {
	f := newInboxFixture(t)
	f.record(t, proposalItem("one", "Profile startup time", "Measure cold startup latency on macOS."),
		proposalItem("two", "Rename config keys", "Settings naming should follow conventions."),
		proposalItem("three", "Add dark theme", "Offer darker colors for terminals."),
		proposalItem("four", "Archive old journals", "Compress finished journals beyond ninety days."))
	keys := map[string]string{}
	for _, entry := range f.inbox(t).Entries {
		keys[strings.Fields(entry.Title)[0]] = entry.Key
	}
	if len(keys) != 4 {
		t.Fatalf("four different proposals did not make four entries: %v", keys)
	}
	change := func(word string, from, to core.ProposalState, id string) (core.ProposalStateReceipt, error) {
		return f.engine.ChangeProposalState(t.Context(), core.ProposalStateChange{Workspace: f.base.Workspace,
			Key: keys[word], From: from, To: to, RequestID: id})
	}
	for _, refused := range [][2]core.ProposalState{
		{core.ProposalRecorded, core.ProposalRecorded}, {core.ProposalInReport, core.ProposalRecorded},
		{core.ProposalInReport, core.ProposalInReport}, {core.ProposalChosen, core.ProposalLeft},
		{core.ProposalChosen, core.ProposalInReport}, {core.ProposalLeft, core.ProposalChosen},
		{core.ProposalLeft, core.ProposalRecorded}, {core.ProposalRecorded, "done"},
	} {
		if _, err := change("Profile", refused[0], refused[1], "refused"); !errors.Is(err, core.ErrInvalid) {
			t.Fatalf("%s -> %s was not refused: %v", refused[0], refused[1], err)
		}
	}
	allowed := []struct {
		word     string
		from, to core.ProposalState
	}{
		{"Profile", core.ProposalRecorded, core.ProposalInReport}, {"Profile", core.ProposalInReport, core.ProposalChosen},
		{"Rename", core.ProposalRecorded, core.ProposalLeft}, {"Add", core.ProposalRecorded, core.ProposalChosen},
		{"Archive", core.ProposalRecorded, core.ProposalInReport}, {"Archive", core.ProposalInReport, core.ProposalLeft},
	}
	var firstReceipt core.ProposalStateReceipt
	for i, step := range allowed {
		receipt, err := change(step.word, step.from, step.to, fmt.Sprintf("step-%d", i))
		if err != nil || receipt.Revision != uint64(i+1) || receipt.To != step.to {
			t.Fatalf("%s %s -> %s refused: %+v %v", step.word, step.from, step.to, receipt, err)
		}
		if i == 0 {
			firstReceipt = receipt
		}
	}
	for _, stale := range []struct {
		word     string
		from, to core.ProposalState
	}{
		{"Profile", core.ProposalInReport, core.ProposalLeft}, {"Rename", core.ProposalRecorded, core.ProposalInReport},
		{"Add", core.ProposalRecorded, core.ProposalLeft}, {"Archive", core.ProposalInReport, core.ProposalChosen},
	} {
		if _, err := change(stale.word, stale.from, stale.to, "stale-"+stale.word); !errors.Is(err, core.ErrConflict) {
			t.Fatalf("stale %s from %s was accepted: %v", stale.word, stale.from, err)
		}
	}
	retry, err := change("Profile", core.ProposalRecorded, core.ProposalInReport, "step-0")
	if err != nil || !sameJSON(t, retry, firstReceipt) {
		t.Fatalf("identical retry did not return the original receipt: %+v %v", retry, err)
	}
	if _, err := change("Profile", core.ProposalRecorded, core.ProposalLeft, "step-0"); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("request ID reuse with another change was accepted: %v", err)
	}
	if _, err := f.engine.ChangeProposalState(t.Context(), core.ProposalStateChange{Workspace: f.base.Workspace,
		Key: "p" + strings.Repeat("0", 24), From: core.ProposalRecorded, To: core.ProposalLeft, RequestID: "absent"}); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("unknown key was accepted: %v", err)
	}
	for _, invalid := range []core.ProposalStateChange{
		{Workspace: f.base.Workspace, Key: "not-a-key", From: core.ProposalRecorded, To: core.ProposalLeft, RequestID: "bad"},
		{Workspace: "relative", Key: keys["Profile"], From: core.ProposalRecorded, To: core.ProposalLeft, RequestID: "bad"},
	} {
		if _, err := f.engine.ChangeProposalState(t.Context(), invalid); !errors.Is(err, core.ErrInvalid) {
			t.Fatalf("invalid change was accepted: %+v %v", invalid, err)
		}
	}
	want := map[string]core.ProposalState{"Profile": core.ProposalChosen, "Rename": core.ProposalLeft,
		"Add": core.ProposalChosen, "Archive": core.ProposalLeft}
	for _, entry := range f.inbox(t).Entries {
		if entry.State != want[strings.Fields(entry.Title)[0]] {
			t.Fatalf("inbox state differs from the changes: %+v", entry)
		}
	}
}

func TestProposalInboxStatesPersistAcrossRestart(t *testing.T) {
	f := newInboxFixture(t)
	f.record(t, proposalItem("one", "Profile startup time", "Measure cold startup latency on macOS."),
		proposalItem("two", "Rename config keys", "Settings naming should follow conventions."))
	before := f.inbox(t)
	moved := before.Entries[0]
	receipt, err := f.engine.ChangeProposalState(t.Context(), core.ProposalStateChange{Workspace: f.base.Workspace,
		Key: moved.Key, From: core.ProposalRecorded, To: core.ProposalInReport, RequestID: "report"})
	if err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(f.config.Directory, "proposal-inbox", "*.jsonl"))
	if err != nil || len(files) != 1 {
		t.Fatalf("state changes are not one workspace file: %v %v", files, err)
	}
	written, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}

	f.reopen(t)
	after := f.inbox(t)
	if len(after.Entries) != len(before.Entries) {
		t.Fatalf("restart changed the inbox: %+v", after)
	}
	for i, entry := range after.Entries {
		wantState := core.ProposalRecorded
		if entry.Key == moved.Key {
			wantState = core.ProposalInReport
		}
		if entry.Key != before.Entries[i].Key || entry.Count != before.Entries[i].Count || entry.State != wantState {
			t.Fatalf("restart lost a key or state: %+v", entry)
		}
	}
	retry, err := f.engine.ChangeProposalState(t.Context(), receipt.ProposalStateChange)
	if err != nil || !sameJSON(t, retry, receipt) {
		t.Fatalf("retry after restart did not return the original receipt: %+v %v", retry, err)
	}
	next, err := f.engine.ChangeProposalState(t.Context(), core.ProposalStateChange{Workspace: f.base.Workspace,
		Key: moved.Key, From: core.ProposalInReport, To: core.ProposalChosen, RequestID: "choose"})
	if err != nil || next.Revision != 2 {
		t.Fatalf("state did not continue after restart: %+v %v", next, err)
	}
	appended, err := os.ReadFile(files[0])
	if err != nil || !bytes.HasPrefix(appended, written) || bytes.Count(appended, []byte("\n")) != 2 {
		t.Fatalf("state file was rewritten instead of appended: %s %v", appended, err)
	}
}

func firstItemKey(source core.ProposalSource) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%d\x00%s", source.RunID, source.Sequence, source.ItemID)))
	return fmt.Sprintf("p%x", sum[:12])
}

func appendEarlierState(t *testing.T, f *inboxFixture, key string, to core.ProposalState) uint64 {
	t.Helper()
	path := filepath.Join(f.config.Directory, "proposal-inbox", fmt.Sprintf("%x.jsonl", sha256.Sum256([]byte(f.base.Workspace))))
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	log, err := recordlog.Open(file, nil)
	if err != nil {
		t.Fatal(err)
	}
	receipt := core.ProposalStateReceipt{ProposalStateChange: core.ProposalStateChange{Workspace: f.base.Workspace,
		Key: key, From: core.ProposalRecorded, To: to, RequestID: fmt.Sprintf("earlier-%d", log.Count()+1)},
		Revision: log.Count() + 1, ChangedAt: time.Now().UTC()}
	raw, err := json.Marshal(map[string]any{"version": 1, "receipt": receipt, "digest": "earlier"})
	if err != nil {
		t.Fatal(err)
	}
	if err := log.Append(raw); err != nil {
		t.Fatal(err)
	}
	return log.Count()
}

func TestProposalInboxCarriesStatesAcrossRegrouping(t *testing.T) {
	f := newInboxFixture(t)
	f.record(t, proposalItem("readme", "Add a folder README", "Explain the folder layout."),
		proposalItem("readme-again", "Folder README", "Describe what it holds."),
		proposalItem("notes", "Write the release notes", "Summarize changes per version."),
		proposalItem("notes-again", "Release notes", "List user-visible fixes."),
		proposalItem("dark", "Add a dark theme", "Offer darker terminal colors."),
		proposalItem("dark-again", "Dark theme", "Respect the system appearance."),
		proposalItem("sync", "Add a sync button", "Trigger a manual sync."),
		proposalItem("sync-again", "Sync button", "Show progress beside it."))
	head, former := map[string]string{}, map[string]string{}
	for _, entry := range f.inbox(t).Entries {
		if entry.Count != 2 || entry.Key != firstItemKey(entry.Sources[0]) {
			t.Fatalf("want four pairs keyed by their first item: %+v", entry)
		}
		word := strings.Fields(entry.Title)[0]
		head[word], former[word] = entry.Key, firstItemKey(entry.Sources[1])
	}
	if len(head) != 4 {
		t.Fatalf("want four pairs: %v", head)
	}

	var lines uint64
	for _, past := range []struct {
		keys map[string]string
		word string
		to   core.ProposalState
	}{
		{former, "Folder", core.ProposalChosen}, {head, "Folder", core.ProposalInReport},
		{head, "Release", core.ProposalChosen}, {former, "Release", core.ProposalLeft},
		{former, "Dark", core.ProposalLeft}, {head, "Dark", core.ProposalChosen},
		{former, "Sync", core.ProposalInReport},
	} {
		lines = appendEarlierState(t, f, past.keys[past.word], past.to)
	}
	want := map[string]core.ProposalState{"Folder": core.ProposalChosen, "Release": core.ProposalLeft,
		"Dark": core.ProposalChosen, "Sync": core.ProposalInReport}
	check := func() {
		t.Helper()
		for _, entry := range f.inbox(t).Entries {
			if word := strings.Fields(entry.Title)[0]; entry.Key != head[word] || entry.State != want[word] {
				t.Fatalf("%s: want key %s in %s: %+v", word, head[word], want[word], entry)
			}
		}
	}
	check()

	_, err := f.engine.ChangeProposalState(t.Context(), core.ProposalStateChange{Workspace: f.base.Workspace,
		Key: former["Sync"], From: core.ProposalInReport, To: core.ProposalChosen, RequestID: "former"})
	if !errors.Is(err, core.ErrConflict) || !strings.Contains(err.Error(), head["Sync"]) {
		t.Fatalf("a former key was not refused with the current key: %v", err)
	}
	receipt, err := f.engine.ChangeProposalState(t.Context(), core.ProposalStateChange{Workspace: f.base.Workspace,
		Key: head["Sync"], From: core.ProposalInReport, To: core.ProposalChosen, RequestID: "choose"})
	if err != nil || receipt.Key != head["Sync"] || receipt.Revision != lines+1 {
		t.Fatalf("the entry's state did not continue from its gathered history: %+v %v", receipt, err)
	}
	want["Sync"] = core.ProposalChosen
	f.reopen(t)
	check()
}

func sameJSON(t *testing.T, a, b any) bool {
	t.Helper()
	x, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	y, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	return bytes.Equal(x, y)
}
