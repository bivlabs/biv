package view

import (
	"encoding/json"
	"testing"

	p "github.com/bivlabs/biv/core/protocol"
)

func note(method, params string) p.Message {
	return p.Message{Method: method, Params: json.RawMessage(params)}
}

func TestSnapshotReplacesOldIncarnationAndOwnsSubsequentDeltas(t *testing.T) {
	state := State{}
	cut := p.AttachResult{Mode: p.AttachSnapshot, Seq: 100, Incarnation: "first", Snapshot: &p.Snapshot{
		Running:   []p.Turn{{ID: "t", Provider: "engine-choice", Items: []p.Item{{ID: "i", Turn: "t", Kind: "future", Detail: &p.ItemDetail{Output: "prefix"}}}}},
		Approvals: []p.Approval{{ID: "a"}}, Questions: []p.Question{{ID: "q"}},
		Auth: []p.AuthState{{Provider: "a", State: p.SignedOut}}, Computer: &p.Computer{Paused: true},
		Quota: []p.QuotaWindow{{Provider: "a", UsedPercent: 51}}, Provider: "a",
	}}
	if err := state.Reset(cut); err != nil {
		t.Fatal(err)
	}
	if state.ActiveTurns["t"].Provider != "engine-choice" || state.Items["i"].Kind != "future" || state.Provider != "a" || state.Auth[0].State != p.SignedOut || !state.Computer.Paused || state.Quota[0].UsedPercent != 51 || state.Approvals["a"].ID != "a" || state.Questions["q"].ID != "q" {
		t.Fatalf("incomplete snapshot: %+v", state)
	}
	d := note("item/delta", `{"seq_from":101,"seq":103,"turn":"t","item":"i","text":"abc","output":"def"}`)
	for range 2 {
		if err := state.Apply(d); err != nil {
			t.Fatal(err)
		}
	}
	if i := state.Items["i"]; i.Text != "abc" || i.Detail.Output != "prefixdef" || cut.Snapshot.Running[0].Items[0].Detail.Output != "prefix" {
		t.Fatalf("duplicate delta or mutated snapshot: %+v", i)
	}
	if err := state.Apply(note("item/delta", `{"seq_from":103,"seq":105,"turn":"t","item":"i","text":"overlap"}`)); err == nil || state.Seq != 103 {
		t.Fatal("unsplittable range applied")
	}
	if err := state.Apply(note("item/completed", `{"seq":106,"item":{"id":"i","turn":"t","kind":"future","state":"completed","text":"final"}}`)); err != nil {
		t.Fatal(err)
	}
	if i := state.Items["i"]; len(state.Order) != 1 || i.Text != "final" || i.Detail != nil || i.Kind != "future" {
		t.Fatalf("not authoritative: %+v", i)
	}
	if err := state.Reset(p.AttachResult{Mode: p.AttachSnapshot, Seq: 1, Incarnation: "second", Snapshot: &p.Snapshot{}}); err != nil {
		t.Fatal(err)
	}
	if state.Seq != 1 || state.Incarnation != "second" || len(state.Items)+len(state.ActiveTurns)+len(state.Order)+len(state.Questions)+len(state.Approvals)+len(state.Auth)+len(state.Quota) != 0 || state.Computer != nil || state.Provider != "" {
		t.Fatalf("stale state after restart: %+v", state)
	}
}

func TestPicturesLocalChangeOutlivesASnapshot(t *testing.T) {
	state := State{}
	if err := state.Apply(note("settings/updated", `{"seq":1,"language":"ko"}`)); err != nil || state.PicturesLocal != nil {
		t.Fatalf("a language change set pictures: %v %v", state.PicturesLocal, err)
	}
	if err := state.Apply(note("settings/updated", `{"seq":2,"language":"ko","pictures_local":true}`)); err != nil || state.PicturesLocal == nil || !*state.PicturesLocal {
		t.Fatalf("on: %v %v", state.PicturesLocal, err)
	}
	if err := state.Reset(p.AttachResult{Mode: p.AttachSnapshot, Seq: 3, Incarnation: "i", Snapshot: &p.Snapshot{}}); err != nil || state.PicturesLocal == nil || !*state.PicturesLocal {
		t.Fatalf("after a snapshot: %v %v", state.PicturesLocal, err)
	}
	if err := state.Apply(note("settings/updated", `{"seq":4,"language":"ko","pictures_local":false}`)); err != nil || *state.PicturesLocal {
		t.Fatalf("off: %v %v", state.PicturesLocal, err)
	}
}

func TestAnsweredKeepsEachThreadsLastPlanAcrossASnapshot(t *testing.T) {
	state := State{}
	for _, n := range []p.Message{
		note("turn/started", `{"seq":1,"turn":{"id":"t1","thread":"a","state":"running","provider":"openai"}}`),
		note("turn/completed", `{"seq":2,"turn":{"id":"t1","thread":"a","state":"completed","provider":"openai"}}`),
		note("turn/completed", `{"seq":3,"turn":{"id":"t2","thread":"a","state":"completed","provider":"anthropic"}}`),
		note("turn/completed", `{"seq":4,"turn":{"id":"t3","thread":"b","state":"completed"}}`),
	} {
		if err := state.Apply(n); err != nil {
			t.Fatal(err)
		}
	}
	if state.Answered["a"] != "anthropic" || state.Answered["b"] != "" {
		t.Fatalf("answered = %v", state.Answered)
	}
	if err := state.Reset(p.AttachResult{Mode: p.AttachSnapshot, Seq: 5, Incarnation: "i", Snapshot: &p.Snapshot{}}); err != nil || state.Answered["a"] != "anthropic" {
		t.Fatalf("after a snapshot: %v %v", state.Answered, err)
	}
}
