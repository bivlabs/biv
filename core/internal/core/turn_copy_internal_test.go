package core

import (
	"errors"
	"testing"
)

func TestCopiedWritersNeverOverlap(t *testing.T) {
	writer := func(copied, exec bool) Run {
		return Run{Request: Request{AllowWrite: true, AllowExec: exec}, TaskRequest: &TaskRequest{OwnCopy: copied}}
	}
	for _, tc := range []struct {
		a, b Run
		want bool
	}{
		{writer(true, true), writer(false, true), true},
		{writer(false, true), writer(true, false), true},
		{writer(true, true), writer(true, true), true},
		{writer(false, false), writer(false, true), false},
	} {
		if got := writersDisjoint(tc.a, tc.b); got != tc.want {
			t.Errorf("writersDisjoint(%+v, %+v) = %t, want %t", tc.a.TaskRequest, tc.b.TaskRequest, got, tc.want)
		}
	}
}

func TestCopiedGraphNodesMayShareAScope(t *testing.T) {
	node := func(id string, copied bool) GraphNode {
		return GraphNode{Task: TaskRequest{RequestID: id, AllowWrite: true, WriteScope: []string{"same.txt"}, OwnCopy: copied}}
	}
	if err := normalizeGraphScopes(&GraphRequest{Nodes: []GraphNode{node("a", true), node("b", true)}}); err != nil {
		t.Fatalf("copied nodes with one scope were refused: %v", err)
	}
	if err := normalizeGraphScopes(&GraphRequest{Nodes: []GraphNode{node("a", false), node("b", true)}}); err != nil {
		t.Fatalf("a copied node beside a shared-folder node was refused: %v", err)
	}
	if err := normalizeGraphScopes(&GraphRequest{Nodes: []GraphNode{node("a", false), node("b", false)}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("two shared-folder nodes with one scope: %v", err)
	}
	refused := node("c", true)
	refused.Task.AllowWrite, refused.Task.WriteScope = false, nil
	if err := normalizeTaskWriteScope(&refused.Task); !errors.Is(err, ErrInvalid) {
		t.Fatalf("own_copy without a write or exec grant: %v", err)
	}
}
