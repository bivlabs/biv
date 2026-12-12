package service_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

const (
	correctionPrompt = "아니, 날짜는 2026-12-07처럼 써 줘"
	correctionQuote  = "날짜는 2026-12-07처럼 써 줘"
	correctionRule   = "Dates in this project are written like 2026-12-07."
	correctionID     = "preference-date-format"
	correctionShared = "모든 프로젝트에서 날짜는 2026-12-07처럼 써 줘"
	correctionBack   = "날짜는 원래대로 써 줘"
	correctionPasted = "이렇게 해 줘"
	correctionNewer  = "아니, 날짜는 꼭 2026-12-07 형식으로 써 줘"
	correctionLatest = "날짜는 꼭 2026-12-07 형식으로 써 줘"
)

var correctionScript = map[string]string{
	"No, use dates in full.":         `[{"name":"date-format","rule":"` + correctionRule + `","quote":"use dates in full."}]`,
	"No:  Write dates out!  Please.": `[{"name":"date-format","rule":"` + correctionRule + `","quote":" Write dates out! "}]`,

	correctionPrompt: `[{"name":"date-format","rule":"` + correctionRule + `","quote":"` + correctionQuote + `","everywhere":true}]`,
	correctionShared: `[{"name":"date-format","rule":"` + correctionRule + `","quote":"` + correctionShared + `","everywhere":true}]`,
	correctionBack:   `[{"name":"date-format","quote":"` + correctionBack + `","withdraw":true}]`,
	correctionPasted: `[{"name":"date-format","rule":"` + correctionRule + `","quote":"` + correctionQuote + `"}]`,
	correctionNewer:  `[{"name":"date-format","rule":"` + correctionRule + `","quote":"` + correctionLatest + `"}]`,
	"앞으로 날짜는 2026-12-07처럼 써 줘": `[{"name":"date-format","rule":"` + correctionRule + `","quote":"날짜는 2026-12-07처럼 써 줘"}]`,
}

type correctionModel struct {
	turnFixture
	calls  chan provider.Input
	briefs chan string
}

func (m correctionModel) Complete(ctx context.Context, in provider.Input, emit func(string) error) (provider.Turn, error) {
	select {
	case m.calls <- in:
	case <-ctx.Done():
		return provider.Turn{}, ctx.Err()
	}
	last := in.Messages[len(in.Messages)-1]
	if last.Role == provider.ToolRole {
		select {
		case m.briefs <- last.Content:
		case <-ctx.Done():
			return provider.Turn{}, ctx.Err()
		}
		return provider.Turn{Text: "Done."}, nil
	}
	corrected, scripted := correctionScript[last.Content]
	offered := slices.ContainsFunc(in.Tools, func(t provider.Tool) bool { return t.Name == "set_brief" })
	if last.Role != provider.User || !scripted || !offered {
		return provider.Turn{Text: "Done."}, nil
	}
	args := `{"kind":"answer","goal":"Explain","for_whom":"owner","done_when":["understood"],"files_estimate":0,"corrected":` + corrected + `}`
	return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "brief", Name: "set_brief", Arguments: []byte(args)}}}, nil
}

type correctionLife struct {
	*memoryLife
	briefs chan string
}

func newCorrectionLife(t *testing.T) correctionLife {
	t.Helper()
	model := correctionModel{calls: make(chan provider.Input, 128), briefs: make(chan string, 16)}
	f := memoryLifeWithBackend(t, true, model)
	f.calls = model.calls
	return correctionLife{f, model.briefs}
}

func (f correctionLife) correctionRecalled(t *testing.T) map[string]string {
	t.Helper()
	var result struct {
		Recall *struct {
			Corrections map[string]string `json:"corrections"`
		} `json:"recall"`
	}
	select {
	case text := <-f.briefs:
		if err := json.Unmarshal([]byte(text), &result); err != nil {
			t.Fatal(text, err)
		}
	default:
		t.Fatal("no set_brief result")
	}
	if result.Recall == nil {
		return nil
	}
	return result.Recall.Corrections
}

func (f correctionLife) correctionEntry(t *testing.T, key memory.Key) (memory.Entry, bool) {
	t.Helper()
	entry, err := f.s.Engine.Memory.Get(key)
	if err != nil {
		return entry, false
	}
	return entry, true
}

func (f correctionLife) correctionPinned(t *testing.T, r core.Run, key memory.Key) bool {
	t.Helper()
	_, events, _, err := f.s.Engine.Snapshot(r.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range events {
		if ev.Kind == "memory_bundle" && ev.Bundle != nil && slices.ContainsFunc(ev.Bundle.Entries, func(e core.BundleEntry) bool { return e.Key == key }) {
			return true
		}
	}
	return false
}

func (f correctionLife) correctionListed(t *testing.T, r core.Run) (p.MemoryControlNote, bool) {
	t.Helper()
	list, err := f.m.Remembered(f.tctx, f.task, listRef(r))
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list.Notes, func(n p.MemoryControlNote) bool { return n.ID == correctionID })
	if i < 0 {
		return p.MemoryControlNote{}, false
	}
	return list.Notes[i], true
}

func TestCorrectionTwiceInAFolderKeepsAProjectRule(t *testing.T) {
	f := newCorrectionLife(t)
	key := memory.Key{Scope: "workspace", Workspace: f.ws, ID: correctionID}
	first, _ := f.turn(t, correctionPrompt, p.InputTyped)
	if got := f.correctionRecalled(t); len(got) != 0 {
		t.Fatalf("first correction recalled %v", got)
	}
	f.turn(t, correctionPrompt, p.InputTyped)
	f.correctionRecalled(t)
	entry, ok := f.correctionEntry(t, key)
	if !ok || entry.Metadata.State != "held" || entry.Metadata.Kind != "inferred" || entry.Content != correctionQuote || entry.Metadata.Detail != correctionRule ||
		entry.Metadata.Presumption == nil || len(entry.Metadata.Presumption.Sessions) != 1 {
		t.Fatalf("one conversation: %+v %+v", entry, entry.Metadata)
	}
	if _, listed := f.correctionListed(t, first); listed {
		t.Fatal("a correction seen in one conversation is listed")
	}

	second, _ := f.turnIn(t, f.newThread(t), correctionPrompt)
	if got := f.correctionRecalled(t); !strings.HasSuffix(got["date-format"], correctionQuote) || strings.HasPrefix(got["date-format"], memory.CorrectionLimitReason) || len(got) != 1 {
		t.Fatalf("recall: %v", got)
	}
	entry, _ = f.correctionEntry(t, key)
	if !entry.Metadata.Presumed() || len(entry.Metadata.Presumption.Sessions) != 2 || entry.Metadata.Presumption.ConfirmedIn != string(second.SessionID) {
		t.Fatalf("two conversations: %+v", entry.Metadata.Presumption)
	}
	quotes := entry.Metadata.OwnerQuotes()
	if len(quotes) < 2 || slices.ContainsFunc(quotes, func(q string) bool { return q != correctionQuote }) {
		t.Fatalf("evidence: %q", quotes)
	}
	if f.correctionPinned(t, second, key) {
		t.Fatal("the confirming conversation loads its own presumption")
	}

	third, _ := f.turnIn(t, f.newThread(t), "make this week's report")
	if !f.correctionPinned(t, third, key) {
		t.Fatal("the next conversation does not load the project rule")
	}
	note, listed := f.correctionListed(t, third)
	if !listed || note.Origin != "worked_out" || note.Content != correctionQuote || len(note.Evidence) < 1 || note.Scope != "workspace" {
		t.Fatalf("listed: %v %+v", listed, note)
	}
	if _, err := f.s.Engine.Memory.Get(memory.Key{Scope: "user", ID: correctionID}); err == nil {
		t.Fatal("a correction without the owner's word for it holds everywhere")
	}
}

func TestCorrectionOnceKeepsNothing(t *testing.T) {
	f := newCorrectionLife(t)
	key := memory.Key{Scope: "workspace", Workspace: f.ws, ID: correctionID}
	f.turn(t, correctionPrompt, p.InputTyped)
	next, _ := f.turnIn(t, f.newThread(t), "make this week's report")
	if f.correctionPinned(t, next, key) {
		t.Fatal("a single correction is loaded")
	}
	if _, listed := f.correctionListed(t, next); listed {
		t.Fatal("a single correction is listed")
	}
}

func TestCorrectionStaysInItsFolder(t *testing.T) {
	f := newCorrectionLife(t)
	key := memory.Key{Scope: "workspace", Workspace: f.ws, ID: correctionID}
	f.turn(t, correctionPrompt, p.InputTyped)
	f.turnIn(t, f.newThread(t), correctionPrompt)
	other, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.n++
	th, err := f.s.Start(f.tctx, f.task, p.ThreadStartParams{Workspace: other, Attendance: p.Attended, RequestKey: fmt.Sprint("thread-", f.n)})
	if err != nil {
		t.Fatal(err)
	}
	elsewhere, _ := f.turnIn(t, th.Thread.ID, "make this week's report")
	if elsewhere.Request.Workspace != other || f.correctionPinned(t, elsewhere, key) {
		t.Fatalf("another folder loads the rule: %s", elsewhere.Request.Workspace)
	}
	if _, err := f.s.Engine.Memory.Get(memory.Key{Scope: "workspace", Workspace: other, ID: correctionID}); err == nil {
		t.Fatal("another folder has the rule")
	}
}

func TestCorrectionWithdrawnIsBlockedForGood(t *testing.T) {
	f := newCorrectionLife(t)
	key := memory.Key{Scope: "workspace", Workspace: f.ws, ID: correctionID}
	f.turn(t, correctionPrompt, p.InputTyped)
	f.turnIn(t, f.newThread(t), correctionPrompt)
	f.turnIn(t, f.newThread(t), correctionBack)
	entry, _ := f.correctionEntry(t, key)
	if !entry.Retracted {
		t.Fatalf("withdrawn rule kept: %+v", entry)
	}
	contradicted, err := f.s.Engine.Memory.Contradicted()
	if err != nil || !slices.ContainsFunc(contradicted, func(s memory.Source) bool { return s.Quote == correctionQuote }) {
		t.Fatal(contradicted, err)
	}
	thread := f.newThread(t)
	f.turnIn(t, thread, correctionPrompt)
	again, _ := f.turnIn(t, thread, "make this week's report")
	entry, _ = f.correctionEntry(t, key)
	if !entry.Retracted || f.correctionPinned(t, again, key) {
		t.Fatalf("a withdrawn rule came back: %+v", entry)
	}
}

func TestCorrectionEverywhereOnlyOnTheOwnersWord(t *testing.T) {
	f := newCorrectionLife(t)
	project := memory.Key{Scope: "workspace", Workspace: f.ws, ID: correctionID}
	shared := memory.Key{Scope: "user", ID: correctionID}
	f.turn(t, correctionPrompt, p.InputTyped)
	if _, ok := f.correctionEntry(t, shared); ok {
		t.Fatal("the model's flag alone made the rule hold everywhere")
	}
	if _, ok := f.correctionEntry(t, project); !ok {
		t.Fatal("no project rule")
	}
	f.turnIn(t, f.newThread(t), correctionShared)
	entry, ok := f.correctionEntry(t, shared)
	if !ok || !entry.Metadata.Presumed() || entry.Metadata.Project != "" || len(entry.Metadata.Presumption.Sessions) != 2 {
		t.Fatalf("everywhere: %v %+v", ok, entry.Metadata)
	}
	local, _ := f.correctionEntry(t, project)
	if !local.Retracted {
		t.Fatal("the project copy stayed")
	}
	contradicted, err := f.s.Engine.Memory.Contradicted()
	if err != nil || len(contradicted) != 0 {
		t.Fatal("moving the rule counted as a contradiction", contradicted, err)
	}
}

func TestCorrectionNeedsTheOwnersTypedWords(t *testing.T) {
	for _, tc := range []struct {
		name, prompt string
		source       p.InputSource
	}{
		{"quote not in the prompt", correctionPasted, p.InputTyped},
		{"pasted", correctionPrompt, p.InputPasted},
		{"asked to keep", "앞으로 날짜는 2026-12-07처럼 써 줘", p.InputTyped},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCorrectionLife(t)
			f.turn(t, tc.prompt, tc.source)
			f.turn(t, tc.prompt, tc.source)
			if entry, ok := f.correctionEntry(t, memory.Key{Scope: "workspace", Workspace: f.ws, ID: correctionID}); ok {
				t.Fatalf("kept: %+v", entry)
			}
		})
	}
}
