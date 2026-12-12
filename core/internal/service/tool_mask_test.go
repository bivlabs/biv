package service_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	p "github.com/bivlabs/biv/core/protocol"
)

type maskOffers struct {
	mu    sync.Mutex
	tools map[string][][]string
}

func (o *maskOffers) backend() *recoveryBackend {
	return &recoveryBackend{call: func(_ context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
		var names []string
		for _, tool := range in.Tools {
			names = append(names, tool.Name)
		}
		if in.WebSearch != nil {
			names = append(names, "search_web")
		}
		if in.ImageGeneration {
			names = append(names, "image_generation")
		}
		o.mu.Lock()
		defer o.mu.Unlock()
		if o.tools == nil {
			o.tools = map[string][][]string{}
		}
		o.tools[in.RunID] = append(o.tools[in.RunID], names)
		return provider.Turn{Text: "masked answer"}, nil
	}}
}

func (o *maskOffers) of(id p.TurnID) [][]string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.tools[string(id)])
}

func maskTurn(t *testing.T, f signInFixture, key string, options *p.TurnOptions) (p.TurnID, p.TurnReceipt) {
	t.Helper()
	q := f.q
	q.RequestKey, q.Options = key, options
	start, err := f.s.StartTurn(f.ctx, f.who, q)
	storagecheck.OK(t, err)
	ended, _ := terminal(t, f, core.RunID(start.Turn.ID))
	if ended.Request.Loop.Version != 1 {
		t.Fatalf("not a loop turn: %+v", ended.Request.Loop)
	}
	receipt, err := service.ReceiptReader{Threads: f.s}.Read(f.ctx, f.who, p.TurnResumeParams{Turn: start.Turn.ID, Mode: p.ResumeObserve})
	storagecheck.OK(t, err)
	return start.Turn.ID, receipt
}

func TestNoToolsTurnEndsWithAnAnswerAndTheNextTurnHasTools(t *testing.T) {
	f := newSignInFixture(t, provider.OpenAI, p.Unattended, false)
	var offers maskOffers
	f.s.Engine.SetOAuthBackend(provider.OpenAI, offers.backend())
	id, receipt := maskTurn(t, f, "none", &p.TurnOptions{NoTools: true})
	if receipt.Outcome != p.RunDone || receipt.Report == "" || len(receipt.ToolsNotOffered) != 0 {
		t.Fatalf("receipt %+v", receipt)
	}
	calls := offers.of(id)
	if len(calls) == 0 {
		t.Fatal("no model call")
	}
	for _, names := range calls {
		if len(names) != 0 {
			t.Fatalf("a turn without tools was offered %v", names)
		}
	}
	next, _ := maskTurn(t, f, "next", nil)
	if calls := offers.of(next); len(calls) == 0 || len(calls[0]) == 0 {
		t.Fatalf("the next turn offered %v", calls)
	}
}

func TestToolListWithoutLoopToolsEndsAndNamesWhatWasNotOffered(t *testing.T) {
	f := newSignInFixture(t, provider.OpenAI, p.Unattended, false)
	var offers maskOffers
	f.s.Engine.SetOAuthBackend(provider.OpenAI, offers.backend())
	asked := []string{"mcp__absent__lookup", "read_file", "image_generation"}
	id, receipt := maskTurn(t, f, "list", &p.TurnOptions{Tools: asked})
	if receipt.Outcome != p.RunDone || receipt.Report == "" {
		t.Fatalf("receipt %+v", receipt)
	}
	calls := offers.of(id)
	if len(calls) == 0 || !slices.Contains(calls[0], "read_file") {
		t.Fatalf("offered %v", calls)
	}
	offered := map[string]bool{}
	for _, names := range calls {
		for _, name := range names {
			if !slices.Contains(asked, name) {
				t.Fatalf("offered %s outside the list", name)
			}
			offered[name] = true
		}
	}
	var missing []string
	for _, name := range asked {
		if !offered[name] {
			missing = append(missing, name)
		}
	}
	if !slices.Contains(missing, "mcp__absent__lookup") || !slices.Equal(receipt.ToolsNotOffered, missing) {
		t.Fatalf("not offered %v, receipt says %v", missing, receipt.ToolsNotOffered)
	}
}

func TestToolOptionsAreRefusedBeforeAnyRun(t *testing.T) {
	f := newSignInFixture(t, provider.OpenAI, p.Unattended, false)
	many := make([]string, p.MaxTurnTools+1)
	for i := range many {
		many[i] = fmt.Sprintf("mcp__svc__t%d", i)
	}
	for i, options := range []*p.TurnOptions{
		{Tools: []string{"no_such_tool"}},
		{Tools: []string{"read_file"}, NoTools: true},
		{Tools: []string{}},
		{Tools: []string{"read_file", "read_file"}},
		{Tools: many},
	} {
		q := f.q
		q.RequestKey, q.Options = fmt.Sprintf("refused-%d", i), options
		if _, err := f.s.StartTurn(f.ctx, f.who, q); !errors.Is(err, core.ErrInvalid) {
			t.Fatalf("%+v: %v", options, err)
		}
	}
	if runs := f.s.Engine.List(); len(runs) != 0 {
		t.Fatalf("a refused turn started %d runs", len(runs))
	}
}
