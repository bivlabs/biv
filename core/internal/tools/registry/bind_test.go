package registry

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

func TestOrderedProjectionKeepsFactoryBytes(t *testing.T) {
	r := New[inputs, string]()
	if err := r.Register(example(), spec("z"), spec("hidden"), spec("a")); err != nil {
		t.Fatal(err)
	}
	for label, schema := range map[string]json.RawMessage{
		"raw": json.RawMessage(" \n{ \"z\": 1.00, \"a\": \"\\u0041\" }\t"),
		"nil": nil, "empty": {},
	} {
		t.Run(label, func(t *testing.T) {
			in := inputs{owner: "run A ", hide: "hidden", schema: schema}
			want := []provider.Tool{
				{Name: "z", Description: "View: run A ", Parameters: schema},
				{Name: "a", Description: "View: run A ", Parameters: schema},
			}
			bound, err := r.Snapshot().Bind(in)
			if err != nil {
				t.Fatal(err)
			}
			defs := bound.Definitions()
			b := []Binding[string]{bound.operations["z"], bound.operations["a"]}
			if len(bound.operations) != len(want) || !reflect.DeepEqual(defs, want) {
				t.Fatalf("projection: %#v, %v", defs, err)
			}
			for i := range b {
				if !reflect.DeepEqual(b[i].Tool, want[i]) {
					t.Fatalf("binding %d: %#v", i, b[i].Tool)
				}
			}
			if len(schema) > 0 {
				defs[0].Parameters[0] = '!'
				b[1].Tool.Parameters[0] = '?'
				if b[0].Tool.Parameters[0] != ' ' || defs[1].Parameters[0] != ' ' || schema[0] != ' ' || !reflect.DeepEqual(bound.Definitions(), want) {
					t.Fatal("projection mutated another binding or the factory schema")
				}
			}
		})
	}
}

func TestNarrowOffersLessButKeepsHandlers(t *testing.T) {
	r := New[inputs, string]()
	if err := r.Register(example(), spec("z"), spec("m"), spec("a")); err != nil {
		t.Fatal(err)
	}
	bound, err := r.Snapshot().Bind(inputs{owner: "run"})
	if err != nil {
		t.Fatal(err)
	}
	Narrow(bound, func(name string) bool { return name != "m" })
	var names []string
	for _, tool := range bound.Definitions() {
		names = append(names, tool.Name)
	}
	if !reflect.DeepEqual(names, []string{"z", "a"}) || !bound.HasHandler("m") {
		t.Fatalf("offer %v, handler kept %t", names, bound.HasHandler("m"))
	}
	Narrow(bound, func(string) bool { return false })
	if len(bound.Definitions()) != 0 || !bound.HasHandler("a") {
		t.Fatalf("empty narrowing left %v", bound.Definitions())
	}
}

func TestInvalidDynamicOfferReturnsNoPartialList(t *testing.T) {
	r := New[inputs, string]()
	first := withOperation(spec("first"), func(op *Operation) { op.Tool.Parameters = json.RawMessage(`true`) })
	if err := r.Register(example(), first, spec("dynamic")); err != nil {
		t.Fatal(err)
	}
	b, err := r.Snapshot().Bind(inputs{schema: json.RawMessage(`{]`)})
	if err == nil || b != nil {
		t.Fatalf("malformed later offer returned %v, %v", b, err)
	}
}

func TestExternalMetadataAndReplayDoNotInferEffects(t *testing.T) {
	s := spec("irreversible_remote_write")
	s.Source = Source{Kind: Plugin, ID: "fixture", Fingerprint: "fixture-v1"}
	s.Effects, s.Opaque, s.Item = 0, true, protocol.ItemEvidence
	r := New[inputs, string]()
	if err := r.Register(example(), s); err != nil {
		t.Fatal(err)
	}
	snap := r.Snapshot()
	bound, err := snap.Bind(example())
	if err != nil || len(bound.operations) != 1 {
		t.Fatalf("bind: %v, %v", bound, err)
	}
	b := bound.operations[s.Name]
	if b.Effects != 0 || !b.Opaque || b.Assess != nil || b.Source != s.Source || b.WorkspaceClaim {
		t.Fatalf("binding inferred evidence, authority or claim: %+v", b)
	}
	in := example()
	in.hide = s.Name
	hidden, err := snap.Bind(in)
	if err != nil || len(hidden.operations) != 0 || hidden.Definitions() != nil {
		t.Fatalf("unoffered: %v, %v", hidden, err)
	}
	if snap.ItemKind(s.Name) != s.Item || snap.ItemKind("Irreversible_remote_write") != protocol.ItemTool {
		t.Fatal("replay lost unoffered metadata or inferred an unknown item kind")
	}
}

func TestConcurrentRunBindingsRetainTheirGrants(t *testing.T) {
	s := spec("scoped")
	factory := s.Factory
	denied := errors.New("write not granted")
	s.Factory = func(in inputs) (Operation, bool) {
		op, offered := factory(in)
		op.WorkspaceClaim = in.write
		op.RequireGrant = func() error {
			if !in.write {
				return denied
			}
			return nil
		}
		return op, offered
	}
	s.Effects = Read | Write
	s.Assess = func(_ context.Context, in inputs, call provider.ToolCall) Assessment[string] {
		return Assessment[string]{Facts: in.owner + ":" + call.ID, Effects: Read}
	}
	r := New[inputs, string]()
	if err := r.Register(example(), s); err != nil {
		t.Fatal(err)
	}
	snap := r.Snapshot()
	type result struct {
		b   *Bound[string]
		err error
	}
	bind := func(owner string, write bool) <-chan result {
		ch := make(chan result, 1)
		go func() {
			b, err := snap.Bind(inputs{owner: owner, write: write, schema: json.RawMessage(`{}`)})
			ch <- result{b, err}
		}()
		return ch
	}
	reader, writer := bind("reader", false), bind("writer", true)
	rb, wb := <-reader, <-writer
	for owner, res := range map[string]result{"reader": rb, "writer": wb} {
		if res.err != nil || len(res.b.Definitions()) != 1 {
			t.Fatalf("%s: bind %v, %v", owner, res.b, res.err)
		}
		b := res.b.operations[s.Name]
		call := provider.ToolCall{ID: "7", Name: "scoped"}
		wantGrant := error(nil)
		if owner == "reader" {
			wantGrant = denied
		}
		if !errors.Is(b.RequireGrant(), wantGrant) || b.WorkspaceClaim != (owner == "writer") {
			t.Fatalf("%s: wrong grant or workspace claim", owner)
		}
		if out, err := b.Run(t.Context(), call); err != nil || out != owner {
			t.Fatalf("%s: handler returned %q, %v", owner, out, err)
		}
		if got := b.Assess(t.Context(), call); got.Facts != owner+":7" || got.Effects != Read || b.Effects != Read|Write {
			t.Fatalf("%s: assessment %+v, possible effects %d", owner, got, b.Effects)
		}
	}
}
