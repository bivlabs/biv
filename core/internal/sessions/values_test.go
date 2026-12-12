package sessions

import (
	"errors"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/runstate"
)

func TestLabelChange(t *testing.T) {
	for _, tc := range []struct {
		name, workspace, session, request, label string
		valid                                    bool
	}{
		{"clear", "/tmp/work", "s", "r", "", true},
		{"rune limit", "/tmp/work", "s", "r", strings.Repeat("界", 120), true},
		{"over limit", "/tmp/work", "s", "r", strings.Repeat("界", 121), false},
		{"relative", "tmp/work", "s", "r", "name", false},
		{"unclean", "/tmp/../work", "s", "r", "name", false},
		{"nul", "/tmp/\x00work", "s", "r", "name", false},
		{"bad session", "/tmp/work", "s/1", "r", "name", false},
		{"missing request", "/tmp/work", "s", "", "name", false},
		{"control", "/tmp/work", "s", "r", "two\nlines", false},
		{"trailing space", "/tmp/work", "s", "r", "name ", false},
		{"malformed UTF-8", "/tmp/work", "s", "r", "\xff", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := (LabelChange{Workspace: tc.workspace, SessionID: runstate.SessionID(tc.session), RequestID: tc.request, Label: tc.label}).Validate()
			if tc.valid && err != nil || !tc.valid && !errors.Is(err, runstate.ErrInvalid) {
				t.Fatalf("Validate() = %v", err)
			}
		})
	}
}

func TestForkOrigin(t *testing.T) {
	for _, tc := range []struct {
		ref   ForkReference
		valid bool
	}{
		{ForkReference{RunID: "source", Sequence: 1}, true}, {ForkReference{RunID: "source"}, false}, {ForkReference{RunID: "../source", Sequence: 1}, false},
		{ForkReference{RunID: "source", Sequence: 1, From: "/old/app"}, true},
		{ForkReference{RunID: "source", Sequence: 1, From: "old/app"}, false},
		{ForkReference{RunID: "source", Sequence: 1, From: "/old/../app"}, false},
	} {
		if err := tc.ref.Validate(); tc.valid && err != nil || !tc.valid && !errors.Is(err, runstate.ErrInvalid) {
			t.Errorf("%+v: %v", tc.ref, err)
		}
	}
	ref := &ForkReference{RunID: "source", Sequence: 1}
	for _, tc := range []struct {
		p     Prior
		valid bool
	}{
		{Prior{Index: 1, Fork: ref}, true}, {Prior{Index: 2, Continued: true}, true}, {Prior{Index: 0}, false},
		{Prior{Index: 1, Fork: ref, Continued: true}, false}, {Prior{Index: 2, Fork: ref}, false},
	} {
		if err := tc.p.ValidateOrigin(); tc.valid && err != nil || !tc.valid && !errors.Is(err, runstate.ErrInvalid) {
			t.Errorf("%+v: %v", tc.p, err)
		}
	}
}

func TestForkFollowsOnlyTheNamedOldFolder(t *testing.T) {
	route := RouteIdentity{Provider: "p", Auth: "key", Model: "m", Binding: "a"}
	source := Prior{Index: 1, Workspace: "/old/app", Route: route}
	for _, tc := range []struct {
		name, workspace, from string
		follows               bool
	}{
		{"same folder", "/old/app", "", true},
		{"other folder without from", "/new/app", "", false},
		{"moved from the source's folder", "/new/app", "/old/app", true},
		{"from another folder", "/new/app", "/elsewhere/app", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fork := Prior{Index: 1, Workspace: tc.workspace, Route: route, Fork: &ForkReference{RunID: "r", Sequence: 1, From: tc.from}}
			if got := fork.ForkFollows(source); got != tc.follows {
				t.Fatalf("ForkFollows() = %t", got)
			}
		})
	}
	moved := Prior{Index: 1, Workspace: "/new/app", Route: route, Fork: &ForkReference{RunID: "r", Sequence: 1, From: "/old/app"}}
	source.Route.Model = "n"
	if moved.ForkFollows(source) {
		t.Fatal("a moved fork changed its route")
	}
}

func TestPriorPrefix(t *testing.T) {
	root := Prior{Index: 1, Workspace: "/work", Route: RouteIdentity{Provider: "p", Auth: "key", Model: "m", Binding: "a"}}
	next := root
	next.Index = 2
	for _, tc := range []struct {
		name   string
		change func(*Prior, *Prior)
		want   error
	}{
		{"same route", func(_, _ *Prior) {}, nil},
		{"gap", func(_, p *Prior) { p.Index = 3 }, runstate.ErrInvalid},
		{"wrong index", func(p, _ *Prior) { p.Index = 2 }, runstate.ErrInvalid},
		{"repin", func(p, _ *Prior) { p.Fork = &ForkReference{RunID: "r", Sequence: 1}; p.Continued = true }, runstate.ErrInvalid},
		{"provider", func(_, p *Prior) { p.Route.Provider = "q" }, ErrRouteMismatch},
		{"auth", func(_, p *Prior) { p.Route.Auth = "other" }, ErrRouteMismatch},
		{"model", func(_, p *Prior) { p.Route.Model = "n" }, ErrRouteMismatch},
		{"account", func(_, p *Prior) { p.Route.Binding = "b" }, ErrRouteMismatch},
		{"explicit route change", func(_, p *Prior) { p.Route.Binding = "b"; p.AllowRouteChange = true }, nil},
		{"import root", func(p, n *Prior) { p.Imported = true; n.Route.Model = "n" }, nil},
		{"workspace pinned even after import", func(p, n *Prior) { p.Imported = true; n.Workspace = "/other"; n.AllowRouteChange = true }, ErrRouteMismatch},
		{"active predecessor", func(p, _ *Prior) { p.Running = true }, ErrActivePrior},
		{"route before active", func(p, n *Prior) { p.Running = true; n.Route.Model = "n" }, ErrRouteMismatch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, n := root, next
			tc.change(&p, &n)
			if err := n.ValidatePrefix([]Prior{p}); !errors.Is(err, tc.want) {
				t.Fatalf("ValidatePrefix() = %v; want %v", err, tc.want)
			}
		})
	}
}
