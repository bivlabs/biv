package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

type inputs struct {
	owner, hide string
	write       bool
	schema      json.RawMessage
}

type testSpec = Spec[inputs, string]

func spec(name string) testSpec {
	return testSpec{
		Name: name, Effects: Read, Item: protocol.ItemTool, Source: Source{Kind: Builtin, ID: "fixture"},
		Factory: func(in inputs) (Operation, bool) {
			return Operation{
				Tool:     provider.Tool{Name: name, Description: "View: " + in.owner, Parameters: in.schema},
				Run:      func(context.Context, provider.ToolCall) (string, error) { return in.owner, nil },
				Validate: func(provider.ToolCall) error { return nil },
			}, name != in.hide
		},
	}
}

func example() inputs { return inputs{schema: json.RawMessage(`{}`)} }

func withOperation(s testSpec, change func(*Operation)) testSpec {
	factory := s.Factory
	s.Factory = func(in inputs) (Operation, bool) {
		op, offered := factory(in)
		change(&op)
		return op, offered
	}
	return s
}

func TestRegisterFailurePublishesNothing(t *testing.T) {
	bad := spec("candidate")
	cases := map[string]testSpec{
		"duplicate already registered": spec("original"),
		"duplicate within batch":       spec("prefix"),
		"reserved":                     spec("hosted"),
		"empty name":                   spec(""),
		"space in name":                spec("two names"),
		"too long":                     spec(strings.Repeat("a", 65)),
	}
	for label, modify := range map[string]func(*testSpec){
		"missing source":          func(s *testSpec) { s.Source = Source{} },
		"unknown source":          func(s *testSpec) { s.Source.Kind = "other" },
		"missing source ID":       func(s *testSpec) { s.Source.ID = " " },
		"missing source revision": func(s *testSpec) { s.Source.Kind = MCP },
		"missing item":            func(s *testSpec) { s.Item = "" },
		"unknown item":            func(s *testSpec) { s.Item = "other" },
		"missing factory":         func(s *testSpec) { s.Factory = nil },
		"missing classification":  func(s *testSpec) { s.Effects = 0 },
		"unknown classification":  func(s *testSpec) { s.Effects |= 128 },
	} {
		s := bad
		modify(&s)
		cases[label] = s
	}
	for label, modify := range map[string]func(*Operation){
		"factory renamed tool": func(op *Operation) { op.Tool.Name = "different" },
		"missing description":  func(op *Operation) { op.Tool.Description = " " },
		"missing schema":       func(op *Operation) { op.Tool.Parameters = nil },
		"empty schema":         func(op *Operation) { op.Tool.Parameters = json.RawMessage{} },
		"malformed schema":     func(op *Operation) { op.Tool.Parameters = json.RawMessage(`{"a":`) },
		"non-schema JSON":      func(op *Operation) { op.Tool.Parameters = json.RawMessage(`null`) },
		"missing handler":      func(op *Operation) { op.Run = nil },
		"missing validator":    func(op *Operation) { op.Validate = nil },
	} {
		cases[label] = withOperation(bad, modify)
	}
	for label, invalid := range cases {
		t.Run(label, func(t *testing.T) {
			r := New[inputs, string]("hosted")
			if err := r.Register(example(), spec("original")); err != nil {
				t.Fatal(err)
			}
			if err := r.Register(example(), spec("prefix"), invalid); err == nil {
				t.Fatal("invalid batch accepted")
			}
			s := r.Snapshot()
			if _, err := s.Extend(example(), spec("prefix"), invalid); err == nil {
				t.Fatal("invalid run-local overlay accepted")
			}
			bound, err := s.Bind(example())
			if err != nil {
				t.Fatal(err)
			}
			defs := bound.Definitions()
			if len(defs) != 1 || defs[0].Name != "original" {
				t.Fatalf("after rejection: %v, %v", defs, err)
			}
			for _, name := range []string{"original", "prefix", invalid.Name} {
				if _, ok := s.Lookup(name); ok != (name == "original") {
					t.Fatalf("after rejection: lookup(%q) = %t", name, ok)
				}
			}
		})
	}
}

func TestReadersSeeWholeGenerations(t *testing.T) {
	r := New[inputs, string]()
	pinned := r.Snapshot()
	var wg sync.WaitGroup
	start := make(chan struct{})
	const batches = 16
	check := func(s Snapshot[inputs, string]) int {
		bound, err := s.Bind(example())
		if err != nil {
			t.Error(err)
			return 0
		}
		defs := bound.Definitions()
		if len(defs)%2 != 0 {
			t.Errorf("partial generation: %d definitions, %v", len(defs), err)
		}
		for i, d := range defs {
			name := fmt.Sprintf("tool_%d", i)
			entry, ok := s.Lookup(name)
			if d.Name != name || !ok || entry.Name != name {
				t.Errorf("order/index disagree at %d: %q, %q, %t", i, d.Name, entry.Name, ok)
			}
		}
		if _, ok := s.Lookup(fmt.Sprintf("tool_%d", len(defs))); ok {
			t.Errorf("index belongs to a later generation")
		}
		return len(defs)
	}
	for range 4 {
		wg.Go(func() {
			<-start
			for range batches {
				check(r.Snapshot())
			}
		})
	}
	close(start)
	for i := range batches {
		if err := r.Register(example(), spec(fmt.Sprintf("tool_%d", 2*i)), spec(fmt.Sprintf("tool_%d", 2*i+1))); err != nil {
			t.Error(err)
			break
		}
	}
	wg.Wait()
	if check(pinned) != 0 || check(r.Snapshot()) != 2*batches {
		t.Fatal("initial or final generation changed")
	}
}
