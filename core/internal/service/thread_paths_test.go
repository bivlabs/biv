package service_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	p "github.com/bivlabs/biv/core/protocol"
)

func threadPathsFolder(t *testing.T, files ...string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	storagecheck.OK(t, err)
	for _, name := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		storagecheck.OK(t, os.MkdirAll(filepath.Dir(full), 0o700))
		storagecheck.OK(t, os.WriteFile(full, []byte("x"), 0o600))
	}
	return dir
}

func threadPathsCaller(t *testing.T, store *control.Store, operator control.Principal, name string, workspaces []string, grants ...string) control.Principal {
	t.Helper()
	issued, err := store.Register(operator, control.Registration{RequestID: name, ClientName: name, Workspaces: workspaces,
		Grants: grants, ExpiresAt: time.Now().Add(time.Hour)})
	storagecheck.OK(t, err)
	who, err := store.Authenticate(issued.Token)
	storagecheck.OK(t, err)
	return who
}

func TestThreadPathsListsTheConversationsFolder(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	store, owner := legacyPrincipal(t)
	e, err := activefixture.New(t, ctx, core.Config{Directory: t.TempDir()})
	storagecheck.OK(t, err)
	t.Cleanup(func() { storagecheck.OK(t, e.Close()) })
	s := service.NewThreads(e, present.English)
	ws := threadPathsFolder(t, "menu.md", "readme.md", "main.go", "docs/menu-old.md", "src/app.go")
	outside := threadPathsFolder(t, "menu-secret.md")
	th, err := s.Start(ctx, owner, p.ThreadStartParams{Workspace: ws, RequestKey: "paths"})
	storagecheck.OK(t, err)
	id := th.Thread.ID
	list := service.ThreadPaths{Threads: s}.List

	for _, tc := range []struct {
		name  string
		query string
		limit int
		want  []p.ThreadPath
	}{
		{"ranked", "menu", 0, []p.ThreadPath{{Path: "menu.md"}, {Path: "docs/menu-old.md"}}},
		{"folder marked", "doc", 0, []p.ThreadPath{{Path: "docs", Dir: true}, {Path: "docs/menu-old.md"}}},
		{"cut at limit", "menu", 1, []p.ThreadPath{{Path: "menu.md"}}},
		{"top level", "", 0, []p.ThreadPath{{Path: "docs", Dir: true}, {Path: "src", Dir: true}, {Path: "main.go"}, {Path: "menu.md"}, {Path: "readme.md"}}},
		{"top level cut", "", 2, []p.ThreadPath{{Path: "docs", Dir: true}, {Path: "src", Dir: true}}},
		{"parent", "../", 0, []p.ThreadPath{}},
		{"sibling folder", "../" + filepath.Base(outside), 0, []p.ThreadPath{}},
		{"absolute", outside, 0, []p.ThreadPath{}},
		{"absolute file", filepath.Join(outside, "menu-secret.md"), 0, []p.ThreadPath{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := list(ctx, owner, p.ThreadPathsParams{Thread: id, Query: tc.query, Limit: tc.limit})
			storagecheck.OK(t, err)
			if got.Paths == nil || !slices.Equal(got.Paths, tc.want) {
				t.Fatalf("paths = %#v, want %#v", got.Paths, tc.want)
			}
		})
	}

	for _, query := range []string{"menu", ""} {
		for _, limit := range []int{-1, core.MaxWorkspacePaths + 1} {
			if _, err := list(ctx, owner, p.ThreadPathsParams{Thread: id, Query: query, Limit: limit}); !errors.Is(err, core.ErrInvalid) {
				t.Fatalf("query %q limit %d: %v, want invalid", query, limit, err)
			}
		}
	}

	read := func(who control.Principal, id p.ThreadID) error {
		cut, err := s.Cut(ctx, who, id)
		if err != nil {
			return err
		}
		_, err = s.Read(ctx, who, p.ThreadReadParams{Thread: id}, cut)
		return err
	}
	elsewhere := threadPathsCaller(t, store, owner, "elsewhere", []string{outside}, "submit", "read")
	unread := threadPathsCaller(t, store, owner, "unread", []string{"/"}, "submit")
	for _, tc := range []struct {
		name string
		who  control.Principal
		id   p.ThreadID
		want error
	}{
		{"other workspace", elsewhere, id, control.ErrForbidden},
		{"no read grant", unread, id, control.ErrForbidden},
		{"unknown thread", owner, "missing", core.ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			readErr := read(tc.who, tc.id)
			got, err := list(ctx, tc.who, p.ThreadPathsParams{Thread: tc.id, Query: "menu"})
			if !errors.Is(readErr, tc.want) || !errors.Is(err, tc.want) || len(got.Paths) != 0 {
				t.Fatalf("thread/read: %v, thread/paths: %v %v; want %v", readErr, err, got.Paths, tc.want)
			}
		})
	}
}

func TestThreadPathsLeavesDotEntriesOutOfTheTopLevel(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	_, owner := legacyPrincipal(t)
	e, err := activefixture.New(t, ctx, core.Config{Directory: t.TempDir()})
	storagecheck.OK(t, err)
	t.Cleanup(func() { storagecheck.OK(t, e.Close()) })
	s := service.NewThreads(e, present.English)
	ws := threadPathsFolder(t, ".env", "docs/guide.md", "a.txt")
	storagecheck.OK(t, os.Mkdir(filepath.Join(ws, ".git"), 0o700))
	th, err := s.Start(ctx, owner, p.ThreadStartParams{Workspace: ws, RequestKey: "dots"})
	storagecheck.OK(t, err)
	for _, tc := range []struct {
		name  string
		query string
		limit int
		want  []p.ThreadPath
	}{
		{"top level", "", 0, []p.ThreadPath{{Path: "docs", Dir: true}, {Path: "a.txt"}}},
		{"filled after dropping", "", 1, []p.ThreadPath{{Path: "docs", Dir: true}}},
		{"typed dot name", ".env", 0, []p.ThreadPath{{Path: ".env"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := service.ThreadPaths{Threads: s}.List(ctx, owner, p.ThreadPathsParams{Thread: th.Thread.ID, Query: tc.query, Limit: tc.limit})
			storagecheck.OK(t, err)
			if !slices.Equal(got.Paths, tc.want) {
				t.Fatalf("paths = %#v, want %#v", got.Paths, tc.want)
			}
		})
	}
}
