package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

type maskSeen struct {
	mu    sync.Mutex
	calls map[string][]provider.Input
}

func (s *maskSeen) record(in provider.Input) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.calls == nil {
		s.calls = map[string][]provider.Input{}
	}
	s.calls[in.RunID] = append(s.calls[in.RunID], in)
	return len(s.calls[in.RunID])
}

func (s *maskSeen) of(id core.RunID) []provider.Input {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls[string(id)])
}

func maskNames(tools []provider.Tool) []string {
	var names []string
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	return names
}

func TestToolMaskNoneOffersNothingAndRefusesAForcedCall(t *testing.T) {
	r := request(t)
	r.AllowWrite, r.AllowExec, r.MaxTurns = true, true, 3
	if err := os.WriteFile(filepath.Join(r.Workspace, "notes.txt"), []byte("mask-sentinel-content"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.ToolMask = &core.ToolMask{}
	var seen maskSeen
	e := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if seen.record(in) == 1 {
			return leadCall("forced", "read_file", `{"path":"notes.txt"}`), nil
		}
		return provider.Turn{Text: "done"}, nil
	}})
	run := offerRun(t, e, r)
	calls := seen.of(run.ID)
	if run.State != core.Completed || len(calls) != 2 {
		t.Fatalf("%s after %d calls: %s", run.State, len(calls), run.Error)
	}
	for _, in := range calls {
		if len(in.Tools) != 0 || in.WebSearch != nil || in.ImageGeneration {
			t.Fatalf("a request without tools was offered %v (search %v, images %t)", maskNames(in.Tools), in.WebSearch, in.ImageGeneration)
		}
	}
	result := calls[1].Messages[len(calls[1].Messages)-1]
	if result.Role != provider.ToolRole || result.ToolCallID != "forced" || !result.IsError ||
		strings.Contains(result.Content, "mask-sentinel-content") {
		t.Fatalf("forced call was not refused: %+v", result)
	}
}

func TestToolMaskOffersOnlyTheNamedTools(t *testing.T) {
	r := request(t)
	r.AllowWrite, r.AllowExec = true, true
	r.ToolMask = &core.ToolMask{Tools: []string{"read_file", "list_files"}}
	var seen maskSeen
	e := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		seen.record(in)
		return provider.Turn{Text: "done"}, nil
	}})
	run := offerRun(t, e, r)
	calls := seen.of(run.ID)
	if run.State != core.Completed || len(calls) != 1 {
		t.Fatalf("%s after %d calls", run.State, len(calls))
	}
	if got := maskNames(calls[0].Tools); !slices.Equal(got, []string{"list_files", "read_file"}) {
		t.Fatalf("offered %v", got)
	}
}

func TestToolMaskGovernsHostedSearchAndImages(t *testing.T) {
	offered := func(t *testing.T, adapter func(backend) provider.Backend, r core.Request) provider.Input {
		t.Helper()
		var seen maskSeen
		e := budgetEngine(t, adapter(backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
			seen.record(in)
			return provider.Turn{Text: "done"}, nil
		}}))
		run := offerRun(t, e, r)
		calls := seen.of(run.ID)
		if run.State != core.Completed || len(calls) != 1 {
			t.Fatalf("%s after %d calls", run.State, len(calls))
		}
		return calls[0]
	}
	search := func(b backend) provider.Backend { return searchBackend{b} }
	images := func(b backend) provider.Backend { return imageBackend{b} }
	for _, c := range []struct {
		name   string
		mask   *core.ToolMask
		search bool
		image  bool
	}{
		{"unmasked", nil, true, true},
		{"none", &core.ToolMask{}, false, false},
		{"named", &core.ToolMask{Tools: []string{"search_web", "image_generation"}}, true, true},
		{"other", &core.ToolMask{Tools: []string{"read_file"}}, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := searchRequest(t, provider.OAuth, "search")
			r.ToolMask = c.mask
			if in := offered(t, search, r); (in.WebSearch != nil) != c.search {
				t.Fatalf("hosted search offered %t, want %t", in.WebSearch != nil, c.search)
			}
			r = request(t)
			r.Auth, r.AllowWrite, r.ToolMask = provider.OAuth, true, c.mask
			if in := offered(t, images, r); in.ImageGeneration != c.image {
				t.Fatalf("hosted images offered %t, want %t", in.ImageGeneration, c.image)
			}
		})
	}
}

func TestToolMaskParseRefusesWhatNoRequestCanOffer(t *testing.T) {
	r := request(t)
	many := make([]string, 65)
	for i := range many {
		many[i] = fmt.Sprintf("mcp__svc__t%d", i)
	}
	for _, names := range [][]string{{"no_such_tool"}, {"read_file", "read_file"}, {"read file"}, {""}, many} {
		r.ToolMask = &core.ToolMask{Tools: names}
		if _, err := core.ParseRequest(r); !errors.Is(err, core.ErrInvalid) {
			t.Fatalf("%v accepted: %v", names, err)
		}
	}
	for _, names := range [][]string{nil, {"read_file", "mcp__svc__lookup", "search_web", "image_generation", "language_set"}, many[:64]} {
		r.ToolMask = &core.ToolMask{Tools: names}
		parsed, err := core.ParseRequest(r)
		if err != nil || parsed.ToolMask == nil || !slices.Equal(parsed.ToolMask.Tools, names) {
			t.Fatalf("%v: %+v %v", names, parsed.ToolMask, err)
		}
	}
}

func TestToolMaskHelperInheritsItAndCannotWiden(t *testing.T) {
	var seen maskSeen
	e := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		seen.record(in)
		if len(in.Messages) == 1 && in.Messages[0].Content == "delegate" {
			return leadCall("spawn", "task_spawn", `{"request_id":"child","prompt":"read only","mode":"plan","max_turns":1,"timeout_seconds":5}`), nil
		}
		return provider.Turn{Text: "done"}, nil
	}})
	r := request(t)
	r.Prompt, r.MaxTurns, r.MaxTasks, r.TaskTurns = "delegate", 4, 1, 2
	r.AllowWrite, r.AllowExec = true, true
	r.ToolMask = &core.ToolMask{Tools: []string{"task_spawn", "read_file"}}
	parent := offerRun(t, e, r)
	children := slotChildren(e, parent.ID)
	if parent.State != core.Completed || len(children) != 1 {
		t.Fatalf("delegation: %s, %d children", parent.State, len(children))
	}
	child := children[0]
	if child.Request.ToolMask == nil || !slices.Equal(child.Request.ToolMask.Tools, r.ToolMask.Tools) {
		t.Fatalf("child mask %+v", child.Request.ToolMask)
	}
	calls := seen.of(child.ID)
	if len(calls) == 0 {
		t.Fatal("child made no model call")
	}
	for _, in := range calls {
		for _, name := range maskNames(in.Tools) {
			if !slices.Contains(r.ToolMask.Tools, name) {
				t.Fatalf("child offered %s outside its parent's mask", name)
			}
		}
		if !slices.Contains(maskNames(in.Tools), "read_file") || in.WebSearch != nil || in.ImageGeneration {
			t.Fatalf("child offer %v", maskNames(in.Tools))
		}
	}
}

func TestRequestWithoutToolMaskKeepsItsBytes(t *testing.T) {
	r := request(t)
	parsed, err := core.ParseRequest(r)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(parsed)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.ToolMask != nil || strings.Contains(string(encoded), "tool_mask") {
		t.Fatalf("unmasked request carries a mask: %s", encoded)
	}
}
