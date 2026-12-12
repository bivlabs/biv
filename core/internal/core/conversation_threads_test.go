package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/saidfixture"
	p "github.com/bivlabs/biv/core/protocol"
)

type saidScript struct {
	mu      sync.Mutex
	calls   map[string]string
	results map[string]provider.Message
}

func (s *saidScript) backend() backend {
	return backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		last := in.Messages[len(in.Messages)-1]
		s.mu.Lock()
		defer s.mu.Unlock()
		if call, ok := s.calls[last.Content]; ok && last.Role == provider.User {
			name, args, _ := strings.Cut(call, " ")
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: last.Content, Name: name, Arguments: json.RawMessage(args)}}}, nil
		}
		if last.Role == provider.ToolRole {
			s.results[last.ToolCallID] = last
		}
		return provider.Turn{Text: "done"}, nil
	}}
}

type saidEngine struct {
	*core.Engine
	script *saidScript
	in     core.Request
	turns  int
}

func saidStart(t *testing.T, calls map[string]string) *saidEngine {
	t.Helper()
	in := request(t)
	script := &saidScript{calls: calls, results: map[string]provider.Message{}}
	e, err := newTestEngine(t, t.Context(), core.Config{Directory: saidfixture.Write(t, in.Workspace), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: script.backend()}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	return &saidEngine{Engine: e, script: script, in: in}
}

func (s *saidEngine) turn(t *testing.T, prompt string, loop bool) string {
	t.Helper()
	s.turns++
	r := s.in
	r.RequestID, r.Prompt, r.MemoryScope, r.MaxTurns = fmt.Sprint("said-turn-", s.turns), prompt, "workspace", 3
	if loop {
		r.Loop = core.LoopRequest{Version: 1}
	}
	if run := offerRun(t, s.Engine, r); run.State != core.Completed {
		t.Fatalf("%s: %s", prompt, run.State)
	}
	s.script.mu.Lock()
	defer s.script.mu.Unlock()
	result, ok := s.script.results[prompt]
	if !ok || result.IsError {
		t.Fatalf("%s: no tool result: %+v", prompt, result)
	}
	return result.Content
}

func (s *saidEngine) listTitles(t *testing.T) map[core.SessionID]string {
	t.Helper()
	page, err := service.NewThreads(s.Engine, present.English).List(t.Context(), saidfixture.Owner(t), p.ThreadListParams{Workspace: s.in.Workspace, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	titles := map[core.SessionID]string{}
	for _, thread := range page.Threads {
		titles[core.SessionID(thread.ID)] = thread.Title
	}
	return titles
}

func saidThreads(t *testing.T, content string) core.ConversationThreads {
	t.Helper()
	var result core.ConversationThreads
	if err := json.Unmarshal([]byte(content), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestLoopConversationSearchNamesEachConversationOnce(t *testing.T) {
	s := saidStart(t, map[string]string{
		"find said words": `conversation_search {"query":"` + saidfixture.Word + `"}`,
		"find receipts":   `conversation_search {"query":"` + saidfixture.Receipt + `","limit":12}`,
	})
	said := saidThreads(t, s.turn(t, "find said words", true))
	receipts := saidThreads(t, s.turn(t, "find receipts", true))
	titles := s.listTitles(t)
	if said.Open != "ctrl+r" || len(said.Matches) != 1 || said.Matches[0].SessionID != saidfixture.Said {
		t.Fatalf("loop search: %+v", said)
	}
	if len(receipts.Matches) != 5 {
		t.Fatalf("receipt conversations: %+v", receipts.Matches)
	}
	seen := map[core.SessionID]bool{}
	for _, match := range append(said.Matches, receipts.Matches...) {
		if seen[match.SessionID] || match.Title == "" || match.Title != titles[match.SessionID] {
			t.Fatalf("row %+v, list titles %v", match, titles)
		}
		seen[match.SessionID] = true
	}
}

func TestConversationSearchFindsOnlyWhatWasSaid(t *testing.T) {
	s := saidStart(t, map[string]string{"find said words": `conversation_search {"query":"` + saidfixture.Word + `"}`})
	var result core.ConversationSearch
	if err := json.Unmarshal([]byte(s.turn(t, "find said words", false)), &result); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, match := range result.Matches {
		got = append(got, fmt.Sprintf("%s:%d:%s", match.RunID, match.Sequence, match.Role))
	}
	slices.Sort(got)
	want := []string{"helper:2:user", "said:3:user", "said:4:assistant"}
	if !result.Complete || !slices.Equal(got, want) {
		t.Fatalf("plain search found %v, want %v", got, want)
	}
}

func TestLoopConversationTitleMatchesListAfterErasure(t *testing.T) {
	s := saidStart(t, map[string]string{"find march": `conversation_search {"query":"March"}`})
	saidfixture.Erase(t, s.Engine, s.in.Workspace)
	found := saidThreads(t, s.turn(t, "find march", true))
	titles := s.listTitles(t)
	if len(found.Matches) != 1 || found.Matches[0].SessionID != saidfixture.Said || found.Matches[0].Sequence != saidfixture.PrefixSequence+2 {
		t.Fatalf("after erasure: %+v", found)
	}
	if title := found.Matches[0].Title; title == "" || title != titles[saidfixture.Said] || strings.Contains(title, saidfixture.Erased) {
		t.Fatalf("row title %q, list title %q", title, titles[saidfixture.Said])
	}
}

func TestLoopConversationReadSkipsSystemText(t *testing.T) {
	read := fmt.Sprintf(`conversation_read {"run_id":%q,"sequence":%d,"before":1,"after":0}`, saidfixture.Said, saidfixture.PrefixSequence+1)
	s := saidStart(t, map[string]string{"read loop": read, "read plain": read})
	for _, tc := range []struct {
		prompt string
		loop   bool
		want   []uint64
	}{
		{"read loop", true, []uint64{saidfixture.PrefixSequence + 1}},
		{"read plain", false, []uint64{saidfixture.PrefixSequence, saidfixture.PrefixSequence + 1}},
	} {
		var result core.ConversationRead
		if err := json.Unmarshal([]byte(s.turn(t, tc.prompt, tc.loop)), &result); err != nil {
			t.Fatal(err)
		}
		var got []uint64
		for _, record := range result.Records {
			got = append(got, record.Sequence)
		}
		if !slices.Equal(got, tc.want) {
			t.Fatalf("%s read %v, want %v", tc.prompt, got, tc.want)
		}
	}
}
