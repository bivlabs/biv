package core_test

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	search "github.com/bivlabs/biv/core/internal/service/threadindex"
	store "github.com/bivlabs/biv/core/internal/store/threadindex"
)

func searchOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func shadowPath(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	searchOK(t, os.Chmod(dir, 0700))
	return filepath.Join(dir, "index.sqlite")
}

func shadowIndex(t *testing.T, e *core.Engine) *store.Index {
	t.Helper()
	i, err := search.Rebuild(t.Context(), e, shadowPath(t))
	searchOK(t, err)
	t.Cleanup(func() { searchOK(t, i.Close()) })
	return i
}

func checkShadowSearch(t *testing.T, e *core.Engine, i *store.Index, query string, limit int, before time.Time,
	eligible func(core.Run) bool, want core.ConversationSearch) {
	t.Helper()
	list := e.List()
	slices.SortFunc(list, func(a, b core.Run) int {
		return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	var runs []search.RunCandidate
	for _, r := range list {
		if eligible(r) {
			runs = append(runs, search.RunCandidate{ID: r.ID, SessionID: r.SessionID, State: r.State})
		}
	}
	sources, err := e.Memory.Forgotten()
	searchOK(t, err)
	got, err := search.NewSearcher(i).Search(t.Context(), query, limit, before, runs, func(run string, seq uint64) bool {
		return slices.ContainsFunc(sources, func(s memory.Source) bool { return s.RunID == run && s.Sequence == seq })
	})
	searchOK(t, err)
	a, err := json.Marshal(want)
	searchOK(t, err)
	b, err := json.Marshal(got)
	searchOK(t, err)
	if !bytes.Equal(a, b) {
		t.Fatalf("query %q:\njournal: %s\nshadow:  %s", query, a, b)
	}
}

func TestConversationShadowSeeded(t *testing.T) {
	const ws = "/work/search"
	rng := rand.New(rand.NewSource(83177))
	date := time.Unix(123456, 12).UTC()
	before := date.Add(time.Hour)
	dir := t.TempDir()
	words := []string{"검색창", "검색", "색", "검", "🤖", "50%", "key_name", "UPPER", "!?\u0022", "before\x00after"}
	for r := range 9 {
		workspace := []string{ws, "/work/other", ws}[r%3]
		events := []core.Event{{Kind: "message", Message: &provider.Message{Role: provider.User, Content: "remembered then erased"}}}
		for range 60 {
			body := words[rng.Intn(len(words))] + " " + words[rng.Intn(len(words))]
			kind := []string{"message", "message", "memory_gate", "input_sources", "message"}[rng.Intn(5)]
			role := []provider.Role{provider.User, provider.Assistant, provider.ToolRole}[rng.Intn(3)]
			event := core.Event{Kind: kind, Message: &provider.Message{Role: role, Content: body}}
			switch rng.Intn(6) {
			case 0:
				event.Time = before
			case 1:
				event.Time = before.Add(time.Nanosecond)
			case 2:
				event.Time = before.Add(-time.Nanosecond)
			}
			events = append(events, event)
		}
		searchEventJournal(t, dir, workspace, fmt.Sprintf("r%d", r), date.Add(time.Duration(r%3)*time.Minute), events)
	}
	e := searchEngine(t, dir)
	idx := shadowIndex(t, e)
	eligible := func(r core.Run) bool { return r.Request.Workspace == ws && r.ID != "r8" && r.State != core.Running }
	compare := func(i *store.Index, query string) core.ConversationSearch {
		t.Helper()
		want, err := core.ScanConversationsAt(e, t.Context(), query, 7, ws, before, eligible)
		searchOK(t, err)
		checkShadowSearch(t, e, i, query, 7, before, eligible, want)
		return want
	}
	for _, q := range append(words, "%", "_", "after", "검색창 UPPER", `" OR 1=1 --`, "absent") {
		compare(idx, q)
	}
	initial := compare(idx, "remembered")
	mark, err := e.Forget(t.Context(), core.ForgetRequest{RequestID: "forget", Key: memory.Key{Scope: "workspace", Workspace: ws},
		Source: &core.ForgetSource{RunID: "r0", Sequence: 2, Start: 0, End: len("remembered")}})
	searchOK(t, err)
	after := compare(idx, "remembered")
	if len(initial.Matches) != len(after.Matches)+1 || initial.Scanned != after.Scanned {
		t.Fatal("forget did not remove exactly one match at the same scan depth")
	}
	erase := core.EraseRequest{Records: []memory.Key{mark.Entry.Key}}
	scope, err := e.EraseScope(t.Context(), erase)
	searchOK(t, err)
	erase.RequestID, erase.Token, erase.OwnerInput = "erase", scope.Token, &core.OwnerInput{}
	_, err = e.Erase(t.Context(), erase)
	searchOK(t, err)
	indexer := search.New(e, idx)
	searchOK(t, indexer.Sync(t.Context()))
	compare(idx, "erased")
	ev, err := e.ChangeSessionLabel(t.Context(), core.SessionLabelChange{Workspace: ws, SessionID: "r0", RequestID: "label", Label: "changed"})
	searchOK(t, err)
	cut, ok, err := idx.Cut(t.Context(), "r0")
	searchOK(t, err)
	if !ok || uint64(cut.Through) >= ev.Sequence {
		t.Fatal("index not behind")
	}
	searchOK(t, indexer.Sync(t.Context()))
	caught := compare(idx, "검색창")
	if caught.Scanned != initial.Scanned+1 {
		t.Fatalf("label not counted: %d vs %d", caught.Scanned, initial.Scanned)
	}
	searchOK(t, idx.Close())
	fresh := shadowIndex(t, e)
	for _, q := range []string{"검색창", "remembered", "erased", "UPPER", "%"} {
		compare(fresh, q)
	}
}

func TestConversationShadowByteOvershoot(t *testing.T) {
	const ws = "/work/overshoot"
	dir := t.TempDir()
	date := time.Unix(101, 0).UTC()
	chunk := strings.Repeat("a", 256<<10)
	message := func(text string) core.Event {
		return core.Event{Kind: "message", Message: &provider.Message{Role: provider.User, Content: text}}
	}
	events := []core.Event{message("hit outside"), message("hit crossing")}
	for range 15 {
		events = append(events, message(chunk))
	}
	events = append(events, message(chunk[:len(chunk)-6]+"hit"), message(chunk), message(chunk), message(chunk))
	events[len(events)-3].Kind = "memory_gate"
	events[len(events)-2].Time = date.Add(time.Hour)
	searchEventJournal(t, dir, ws, "run", date, events)
	e := searchEngine(t, dir)
	idx := shadowIndex(t, e)
	_, err := e.Forget(t.Context(), core.ForgetRequest{RequestID: "large", Key: memory.Key{Scope: "workspace", Workspace: ws},
		Source: &core.ForgetSource{RunID: "run", Sequence: uint64(len(events) + 1)}})
	searchOK(t, err)
	before := date.Add(time.Hour)
	all := func(core.Run) bool { return true }
	want, err := core.ScanConversationsAt(e, t.Context(), "hit", 3, ws, before, all)
	searchOK(t, err)
	if want.Complete || len(want.Matches) != 1 || want.Scanned != 21 {
		t.Fatalf("fixture missed boundary: %+v", want)
	}
	checkShadowSearch(t, e, idx, "hit", 3, before, all, want)
}
