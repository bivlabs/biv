package core_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/core/testdata/storagefixture"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service/testdata/indexfixture"
)

func searchJournal(t *testing.T, dir, workspace, id string, created time.Time, messages []provider.Message) {
	t.Helper()
	events := make([]core.Event, len(messages))
	for i := range messages {
		events[i] = core.Event{Kind: "message", Message: &messages[i]}
	}
	searchEventJournal(t, dir, workspace, id, created, events)
}

func searchEventJournal(t *testing.T, dir, workspace, id string, created time.Time, events []core.Event) {
	t.Helper()
	run := core.Run{ID: core.RunID(id), SessionID: core.SessionID(id), SessionIndex: 1, CreatedAt: created,
		Request: core.Request{RequestID: id, Workspace: workspace}, State: core.Running}
	var data bytes.Buffer
	enc := json.NewEncoder(&data)
	write := func(n int, event core.Event) {
		t.Helper()
		event.RunID, event.Sequence = run.ID, uint64(n)
		if event.Time.IsZero() {
			event.Time = created
		}
		if event.Run != nil {
			event.Run.Sequence, event.Run.UpdatedAt = event.Sequence, event.Time
		}
		if err := enc.Encode(event); err != nil {
			t.Fatal(err)
		}
	}
	write(1, core.Event{Kind: "state", Run: &run})
	for i, event := range events {
		write(i+2, event)
	}
	run.State = core.Completed
	write(len(events)+2, core.Event{Kind: "state", Run: &run})
	runs := filepath.Join(dir, "runs")
	if err := os.MkdirAll(runs, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runs, id+".jsonl"), data.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
}

func searchEngine(t *testing.T, dir string) *core.Engine {
	t.Helper()
	e, err := newTestEngine(t, t.Context(), fixtureConfig(t, core.Config{Directory: dir}))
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

func TestStorageCharacterizationConversationSearch(t *testing.T) {
	for _, caught := range []bool{false, true} {
		t.Run(fmt.Sprintf("caught=%t", caught), func(t *testing.T) { characterizeSearch(t, caught) })
	}
}

func characterizeSearch(t *testing.T, caught bool) {
	dir := t.TempDir()
	const ws = storagefixture.Workspace
	date := time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC)
	searchJournal(t, dir, ws, "a", date, []provider.Message{
		{Role: provider.User, Content: "검색창 INDEX 50% key_name?"},
		{Role: provider.Assistant, Content: "검색창 index: punctuation!?"},
		{Role: provider.User, Content: "forgottenword"},
		{Role: provider.ToolRole, Content: "검색창 hidden tool output"},
	})
	searchJournal(t, dir, ws, "b", date, []provider.Message{{Role: provider.Assistant, Content: "검색창 index"}})
	searchJournal(t, dir, ws, "c", date.Add(time.Hour), []provider.Message{
		{Role: provider.User, Content: "index only, no full phrase"},
		{Role: provider.Assistant, Content: "검색 결과"},
		{Role: provider.Assistant, Content: strings.Repeat("길", 510) + "끝!?tail"},
	})
	searchJournal(t, dir, "/work/other", "foreign", date, []provider.Message{{Role: provider.User, Content: "foreignword"}})
	e := searchEngine(t, dir)
	idx := shadowIndex(t, e)
	reader := indexfixture.New(t, e, caught)
	lookup := func(workspace, term string) core.ConversationSearch {
		t.Helper()
		result, err := core.SearchConversations(t.Context(), e, core.ConversationQuery{Workspace: workspace, Query: term},
			func(r core.Run) bool { return r.Request.Workspace == ws }, reader.Search)
		if err != nil {
			t.Fatal(err)
		}
		checkShadowSearch(t, e, idx, term, 12, date.Add(24*time.Hour), func(r core.Run) bool {
			return r.State != core.Running && r.Request.Workspace == workspace && r.Request.Workspace == ws
		}, result)
		return result
	}
	results := map[string]core.ConversationSearch{"before-forget": lookup(ws, "forgottenword")}
	_, err := e.Forget(t.Context(), core.ForgetRequest{Key: memory.Key{Scope: "workspace", Workspace: ws},
		RequestID: "forget-source", Source: &core.ForgetSource{RunID: "a", Sequence: 4}})
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"검색창", "검색", "색", "검색창 index", "%", "_", "!?", "forgottenword", "foreignword"} {
		results[q] = lookup(ws, q)
	}
	results["ungranted-workspace"] = lookup("/work/other", "foreignword")
	storagefixture.Golden(t, "conversation-search", results)
	reader.Verify(t)
}

func TestStorageCharacterizationConversationSearchBudgets(t *testing.T) {
	date := time.Unix(1000, 0).UTC()
	const ws = storagefixture.Workspace
	user := func(text string) provider.Message { return provider.Message{Role: provider.User, Content: text} }
	results := map[string]core.ConversationSearch{}
	for _, budget := range []string{"runs", "events", "bytes"} {
		if !t.Run(budget, func(t *testing.T) {
			dir := t.TempDir()
			switch budget {
			case "runs":
				for i := range 257 {
					var messages []provider.Message
					if i <= 1 {
						messages = []provider.Message{user(fmt.Sprintf("needle %d", i))}
					}
					searchJournal(t, dir, ws, fmt.Sprintf("r%03d", i), date.Add(time.Duration(i)*time.Second), messages)
				}
			case "events":
				messages := make([]provider.Message, 4096)
				messages[0], messages[1] = user("needle outside"), user("needle inside")
				for i := 2; i < len(messages); i++ {
					messages[i] = user("filler")
				}
				searchJournal(t, dir, ws, budget, date, messages)
			case "bytes":
				const chunk = 256 << 10
				const inside = "needle inside"
				messages := []provider.Message{user("needle outside"), user(inside)}
				for n := 4<<20 - len(inside); n > 0; n -= chunk {
					messages = append(messages, user(strings.Repeat("x", min(chunk, n))))
				}
				searchJournal(t, dir, ws, budget, date, messages)
			}
			e := searchEngine(t, dir)
			result, err := e.SearchConversations(t.Context(), core.ConversationQuery{Workspace: ws, Query: "needle"}, func(core.Run) bool { return true })
			if err != nil {
				t.Fatal(err)
			}
			checkShadowSearch(t, e, shadowIndex(t, e), "needle", 12, date.Add(24*time.Hour),
				func(r core.Run) bool { return r.Request.Workspace == ws && r.State != core.Running }, result)
			results[budget] = result
			for _, caught := range []bool{false, true} {
				reader := indexfixture.New(t, e, caught)
				got, err := core.SearchConversations(t.Context(), e, core.ConversationQuery{Workspace: ws, Query: "needle"}, func(core.Run) bool { return true }, reader.Search)
				if err != nil {
					t.Fatal(err)
				}
				a, err := json.Marshal(got)
				searchOK(t, err)
				b, err := json.Marshal(result)
				searchOK(t, err)
				if !bytes.Equal(a, b) {
					t.Fatalf("caught %t: %s vs %s", caught, a, b)
				}
				reader.Verify(t)
			}
		}) {
			return
		}
	}
	storagefixture.Golden(t, "search-budgets", results)
}
