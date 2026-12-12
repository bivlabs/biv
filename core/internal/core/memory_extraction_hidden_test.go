package core_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/service/threadindex"
	store "github.com/bivlabs/biv/core/internal/store/threadindex"
	"github.com/bivlabs/biv/core/internal/testdata/saidfixture"
	p "github.com/bivlabs/biv/core/protocol"
)

const memoryHiddenWord = "quillmarrow"

func TestMemoryExtractionRunIsNoConversation(t *testing.T) {
	search := `conversation_search {"query":"` + memoryHiddenWord + `"}`
	s := saidStart(t, map[string]string{"find hidden": search, "find hidden loop": search})
	ws, who, ctx := s.in.Workspace, saidfixture.Owner(t), t.Context()
	seed := s.in
	seed.RequestID, seed.Prompt, seed.MemoryScope, seed.OwnerInput = "hidden-seed", "Keep the shop sign blue.", "workspace", &core.OwnerInput{}
	source := offerRun(t, s.Engine, seed)
	said := runEvent(t, s.Engine, source.ID, func(e core.Event) bool { return e.Message != nil && e.Message.Role == provider.User })
	extract := s.in
	extract.RequestID, extract.Mode, extract.MaxTurns = "memory-extract-hidden", "plan", 1
	extract.Prompt = "Biv memory extraction v1 " + memoryHiddenWord
	extract.MemoryExtraction = &core.MemoryExtraction{SessionID: source.SessionID,
		Sources: []core.MemoryEventReference{{RunID: source.ID, Sequence: said.Sequence}}}
	hidden := offerRun(t, s.Engine, extract)
	if hidden.State != core.Completed || !core.MemoryExtractionRun(hidden) || core.MemoryExtractionRun(source) {
		t.Fatalf("extraction run %s: %s", hidden.State, hidden.Error)
	}

	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	idx, err := store.OpenIndex(ctx, filepath.Join(dir, "index.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := idx.Close(); err != nil {
			t.Error(err)
		}
	})
	reader := threadindex.NewReader(idx, nil)
	if err := reader.Indexer(s.Engine).Sync(ctx); err != nil {
		t.Fatal(err)
	}
	cuts, err := idx.Cuts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cuts {
		if c.RunID == string(hidden.ID) {
			t.Fatal("the thread index holds the extraction run")
		}
	}

	indexed, _ := service.NewHistoryReaders(s.Engine, present.English, reader)
	for name, threads := range map[string]*service.Threads{"journal": service.NewThreads(s.Engine, present.English), "index": indexed} {
		page, err := threads.List(ctx, who, p.ThreadListParams{Workspace: ws, Limit: 100})
		if err != nil || len(page.Threads) == 0 || page.Threads[0].ID != p.ThreadID(source.SessionID) {
			t.Fatalf("%s: the newest conversation is not the person's: %+v %v", name, page.Threads, err)
		}
		for _, thread := range page.Threads {
			if thread.ID == p.ThreadID(hidden.SessionID) {
				t.Fatalf("%s: the list shows the extraction run", name)
			}
		}
		found, err := service.ThreadSearch{Threads: threads}.Search(ctx, who, p.ThreadSearchParams{Workspace: ws, Query: memoryHiddenWord})
		if err != nil || len(found.Matches) != 0 {
			t.Fatalf("%s: thread/search found the extraction prompt: %+v %v", name, found.Matches, err)
		}
	}

	raw, err := s.SearchConversations(ctx, core.ConversationQuery{Workspace: ws, Query: memoryHiddenWord}, func(core.Run) bool { return true })
	if err != nil || slices.ContainsFunc(raw.Matches, func(m core.ConversationMatch) bool { return m.RunID == hidden.ID }) {
		t.Fatalf("raw conversation search found the extraction prompt: %+v %v", raw.Matches, err)
	}
	for prompt, loop := range map[string]bool{"find hidden": false, "find hidden loop": true} {
		var found core.ConversationSearch
		if err := json.Unmarshal([]byte(s.turn(t, prompt, loop)), &found); err != nil {
			t.Fatal(err)
		}
		for _, match := range found.Matches {
			if match.RunID == hidden.ID {
				t.Fatalf("%s: conversation_search found the extraction prompt: %+v", prompt, match)
			}
		}
	}
	s.script.mu.Lock()
	s.script.calls["read hidden"] = fmt.Sprintf(`conversation_read {"run_id":%q,"sequence":1}`, hidden.ID)
	s.script.mu.Unlock()
	read := s.in
	read.RequestID, read.Prompt, read.MemoryScope, read.MaxTurns = "read-hidden", "read hidden", "workspace", 3
	offerRun(t, s.Engine, read)
	s.script.mu.Lock()
	result, ok := s.script.results["read hidden"]
	s.script.mu.Unlock()
	if !ok || !result.IsError {
		t.Fatalf("conversation_read opened the extraction run: %+v", result)
	}
}
