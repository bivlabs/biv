package desktop

import (
	"bytes"
	"testing"
)

func TestDesktopDragTranscript(t *testing.T) {
	ctx, dir, l := session(t)
	var f *fakeHelper
	client := admitProgram(t, ctx, l, func() { f = connectFake(t, ctx, dir) })
	f.wire = bytes.Split(fixture(t, "drag.jsonl"), []byte("\n"))
	d := Drag{App: "example.notes", X: 3, Y: 4, ToX: 40, ToY: 50}
	resolved := make(chan DragTarget, 1)
	finished := make(chan error, 1)
	go func() {
		target, err := client.ResolveDrag(ctx, d)
		if err != nil {
			finished <- err
			return
		}
		resolved <- target
		result, err := client.Drag(ctx, d)
		if err == nil && !result.Applied {
			t.Error("missing drag receipt")
		}
		finished <- err
	}()
	f.exchange(t)
	select {
	case target := <-resolved:
		want := DragTarget{From: Target{BundleID: d.App, Role: "row", Title: "Draft", Identifier: "draft"},
			To: Target{BundleID: d.App, Role: "row", Title: "Archive", Identifier: "archive"}}
		if target != want {
			t.Fatalf("resolved %+v", target)
		}
	case err := <-finished:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	f.exchange(t)
	must(t, <-finished)
	if len(f.wire) != 0 {
		t.Fatal("transcript not exhausted")
	}
}
