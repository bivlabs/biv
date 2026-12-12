package conn

import (
	"slices"
	"testing"
	"testing/synctest"

	p "github.com/bivlabs/biv/core/protocol"
)

func TestThreadPathsWire(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, c, e := pipe(t)
		q := p.ThreadPathsParams{Thread: "thread", Query: "read", Limit: 10}
		want := []p.ThreadPath{{Path: "docs", Dir: true}, {Path: "docs/readme.md"}}
		type answer struct {
			r   p.ThreadPathsResult
			err error
		}
		done := make(chan answer, 1)
		go func() {
			r, err := c.ThreadPaths(ctx, q)
			done <- answer{r, err}
		}()
		m := e.read(t)
		if m.Method != "thread/paths" || unmarshal[p.ThreadPathsParams](t, m.Params) != q {
			t.Fatal(m)
		}
		e.send(t, p.Message{ID: m.ID, Result: raw(t, p.ThreadPathsResult{Paths: want})})
		got := take(t, ctx, done)
		if got.err != nil || !slices.Equal(got.r.Paths, want) {
			t.Fatalf("%+v", got)
		}
	})
}

func TestThreadRouteWire(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, c, e := pipe(t)
		q := p.ThreadRouteParams{RequestKey: "key", Thread: "thread", Plan: p.RoutePlanClaude}
		want := p.ThreadRouteResult{Plan: p.RoutePlanClaude, Result: p.RouteChanged}
		type answer struct {
			r   p.ThreadRouteResult
			err error
		}
		done := make(chan answer, 1)
		go func() {
			r, err := c.ThreadRoute(ctx, q)
			done <- answer{r, err}
		}()
		m := e.read(t)
		if m.Method != p.ThreadRouteMethod || unmarshal[p.ThreadRouteParams](t, m.Params) != q {
			t.Fatal(m)
		}
		e.send(t, p.Message{ID: m.ID, Result: raw(t, want)})
		if got := take(t, ctx, done); got.err != nil || got.r != want {
			t.Fatalf("%+v", got)
		}
	})
}
