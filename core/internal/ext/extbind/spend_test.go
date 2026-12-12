package extbind

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/ext/spend"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/stateboot"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var spendNoon = func() time.Time { return time.Date(2030, 1, 2, 12, 0, 0, 0, time.UTC) }

type spendModel struct {
	provider.Backend
	mu      sync.Mutex
	batches [][]provider.ToolCall
}

func (m *spendModel) Complete(_ context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
	if len(in.Tools) == 0 {
		return provider.Turn{Text: "done"}, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.batches) == 0 || len(m.batches[0]) == 0 {
		m.batches = m.batches[min(1, len(m.batches)):]
		return provider.Turn{Text: "done"}, nil
	}
	calls := m.batches[0]
	m.batches = m.batches[1:]
	return provider.Turn{ToolCalls: calls}, nil
}

func (*spendModel) Compact(context.Context, provider.Input) (provider.Compacted, error) {
	return provider.Compacted{Messages: []provider.Message{{Role: provider.Assistant, Content: "summary"}}}, nil
}

type spendFixture struct {
	*fixture
	binder *Binder
	calls  map[string]*atomic.Int32
}

func newSpendFixture(t *testing.T, batches ...[]provider.ToolCall) *spendFixture {
	s := &spendFixture{calls: map[string]*atomic.Int32{"search": {}, "read": {}}}
	s.fixture = configuredFixture(t, func(f *fixture, b *Binder) {
		s.binder = b
		var err error
		if b.spend, err = spend.Open(f.ctx, b.db, spendNoon, time.UTC); err != nil {
			t.Fatal(err)
		}
		f.config.Backends = map[provider.Name]provider.Backend{provider.OpenAI: &spendModel{batches: batches}}
	})
	for name, price := range map[string]mcp.Meta{"search": {spend.PriceKey: map[string]any{"amount": "0.30", "currency": "USD"}}, "read": nil} {
		calls := s.calls[name]
		tool := &mcp.Tool{Name: name, Description: name + " notes", InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false}`), Meta: price}
		s.server.AddTool(tool, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			calls.Add(1)
			r := text("called:" + name)
			if price != nil {
				r.Meta = mcp.Meta{spend.SpentKey: map[string]any{"amount": "0.25", "currency": "USD"}}
			}
			return r, nil
		})
	}
	return s
}

func (s *spendFixture) restart() {
	s.t.Helper()
	if err := s.engine.Close(); err != nil {
		s.t.Fatal(err)
	}
	b, err := Open(s.ctx, s.binder.db, s.binder.options)
	if err != nil {
		s.t.Fatal(err)
	}
	if b.spend, err = spend.Open(s.ctx, s.binder.db, spendNoon, time.UTC); err != nil {
		s.t.Fatal(err)
	}
	b.connect, s.binder, s.config.ExtTools = s.binder.connect, b, b
	if s.config.State, err = stateboot.EngineStores(s.ctx, b.db, filepath.Join(s.config.Directory, "skills")); err != nil {
		s.t.Fatal(err)
	}
	if s.engine, err = core.New(s.ctx, s.config); err != nil {
		s.t.Fatal(err)
	}
}

func (s *spendFixture) status(service string) spend.Status {
	s.t.Helper()
	st, err := s.binder.spend.Status(s.ctx, service)
	if err != nil {
		s.t.Fatal(err)
	}
	return st
}

func spendCall(id, tool string) provider.ToolCall {
	return provider.ToolCall{ID: id, Name: "mcp__notes__" + tool, Arguments: json.RawMessage(`{}`)}
}

func spendLimit(id, args string) provider.ToolCall {
	return provider.ToolCall{ID: id, Name: "set_spend_limit", Arguments: json.RawMessage(args)}
}

func spendNotices(events []core.Event, callID string) []string {
	var kinds []string
	for _, ev := range events {
		if n := ev.Extension; ev.Kind == "ext_notice" && n != nil && n.CallID == callID {
			kinds = append(kinds, n.Event+"/"+n.Outcome)
		}
	}
	return kinds
}

func TestSpendLimitSetInWordsHoldsAcrossRestart(t *testing.T) {
	s := newSpendFixture(t,
		[]provider.ToolCall{spendLimit("limit", `{"service":"notes","amount":"1.00","currency":"USD"}`)}, nil,
		[]provider.ToolCall{brief("answer"), spendCall("s1", "search"), spendCall("s2", "search"), spendCall("s3", "search")}, nil,
		[]provider.ToolCall{brief("answer"), spendCall("s4", "search")}, nil)
	m := result(t, s.wait(s.submit(loop()).ID, ""), "limit")
	var set spend.Status
	if err := json.Unmarshal([]byte(m.Content), &set); m.IsError || err != nil || set.Limit == nil || *set.Limit != (spend.Amount{Micros: 1_000_000, Currency: "USD"}) || len(set.SpentToday) != 0 {
		t.Fatalf("set_spend_limit: %+v", m)
	}
	events := s.wait(s.submit(loop()).ID, "")
	for _, id := range []string{"s1", "s2", "s3"} {
		if m := result(t, events, id); m.IsError {
			t.Fatalf("%s within the limit: %+v", id, m)
		}
	}
	if got := s.status("notes").SpentToday; s.calls["search"].Load() != 3 || !slices.Equal(got, []spend.Amount{{Micros: 750_000, Currency: "USD"}}) {
		t.Fatalf("calls %d, spent %+v", s.calls["search"].Load(), got)
	}
	s.restart()
	events = s.wait(s.submit(loop()).ID, "")
	if m := result(t, events, "s4"); !m.IsError || s.calls["search"].Load() != 3 {
		t.Fatalf("fourth call after a restart: %+v, server calls %d", m, s.calls["search"].Load())
	}
	if got := spendNotices(events, "s4"); !slices.Equal(got, []string{"spend_refused/over_limit"}) {
		t.Fatalf("notices for the refused call: %v", got)
	}
}

func TestSpendUnmeasurableToolUnderLimit(t *testing.T) {
	s := newSpendFixture(t,
		[]provider.ToolCall{spendLimit("limit", `{"service":"notes","amount":"1.00","currency":"USD"}`)}, nil,
		[]provider.ToolCall{spendLimit("euro", `{"service":"notes","amount":"1.00","currency":"EUR"}`), spendLimit("other", `{"service":"other","amount":"1.00","currency":"USD"}`)}, nil,
		[]provider.ToolCall{brief("answer"), spendCall("r1", "read")}, nil)
	if m := result(t, s.wait(s.submit(loop()).ID, ""), "limit"); m.IsError {
		t.Fatal(m)
	}
	events := s.wait(s.submit(loop()).ID, "")
	for _, id := range []string{"euro", "other"} {
		if m := result(t, events, id); !m.IsError {
			t.Fatalf("%s: an unenforceable limit was accepted: %+v", id, m)
		}
	}
	if kept := s.status("notes").Limit; kept == nil || kept.Currency != "USD" || s.status("other").Limit != nil {
		t.Fatalf("limits changed: %+v", kept)
	}
	events = s.wait(s.submit(loop()).ID, "")
	if m := result(t, events, "r1"); !m.IsError || s.calls["read"].Load() != 0 {
		t.Fatalf("an unpriced tool ran under a limit: %+v", m)
	}
	if got := spendNotices(events, "r1"); !slices.Equal(got, []string{"spend_refused/unmeasurable"}) {
		t.Fatalf("notices for the refused call: %v", got)
	}
}

func TestSpendLimitOfferedOnlyWithPrices(t *testing.T) {
	for _, priced := range []bool{false, true} {
		f := newFixture(t)
		tool := &mcp.Tool{Name: "read", InputSchema: json.RawMessage(`{"type":"object"}`)}
		if priced {
			tool.Meta = mcp.Meta{spend.PriceKey: map[string]any{"amount": "0.30", "currency": "USD"}}
		}
		f.server.AddTool(tool, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) { return text("read"), nil })
		events := f.wait(f.submit(loop()).ID, "")
		i := slices.IndexFunc(events, func(e core.Event) bool { return e.Prefix != nil })
		if i < 0 {
			t.Fatal("no provider prefix")
		}
		data, err := json.Marshal(events[i].Prefix.Tools)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte(`"set_spend_limit"`)) != priced {
			t.Fatalf("priced=%v: set_spend_limit offered=%v", priced, !priced)
		}
	}
}
