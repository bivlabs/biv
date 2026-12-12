package browser

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/core/admission"
)

func TestFreshBrowserProjectsProgressBesideQueuedWorkspace(t *testing.T) {
	m, listener, ctx := resourceBrowser(t)
	a, cancelA := context.WithCancel(ctx)
	defer cancelA()
	first := make(chan error, 1)
	go func() {
		_, err := m.Read(a, Request{URL: "https://fixture.example", Workspace: "/a", RunID: "run-a", RequestID: "read"})
		first <- err
	}()
	peerA := acceptResourcePeer(t, listener)
	queued, cancelQueued := context.WithCancel(ctx)
	defer cancelQueued()
	second := make(chan error, 1)
	go func() {
		_, err := m.Observe(queued, HTMLRequest{HTML: "<p>a</p>", Width: 800, Height: 600,
			Workspace: "/a", RunID: "run-a", RequestID: "observe"})
		second <- err
	}()
	awaitBrowserSchedule(t, ctx, m, func(s admission.Snapshot) bool {
		return len(s.Waiting) == 1 && s.Waiting[0].Reason == "workspace_limit"
	})
	b, cancelB := context.WithCancel(ctx)
	defer cancelB()
	third := make(chan error, 1)
	go func() {
		_, err := m.Observe(b, HTMLRequest{HTML: "<p>b</p>", Width: 800, Height: 600,
			Workspace: "/b", RunID: "run-b", RequestID: "observe"})
		third <- err
	}()
	peerB := acceptResourcePeer(t, listener)
	snapshot, _ := m.Scheduling("")
	if len(snapshot.Active) != 2 || len(snapshot.Waiting) != 1 || peerA.Directory == peerB.Directory {
		t.Fatalf("fresh projects did not run independently: %+v, %+v, %+v", snapshot, peerA, peerB)
	}
	cancelA()
	awaitBrowserFailure(t, ctx, first)
	if _, err := os.Stat(peerA.Directory); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("first temporary profile survived resource release: %v", err)
	}
	peerQueued := acceptResourcePeer(t, listener)
	if peerQueued.Directory == peerA.Directory || peerQueued.Directory == peerB.Directory {
		t.Fatal("fresh profile directory was shared")
	}
	for _, peer := range []resourcePeer{peerA, peerB, peerQueued} {
		if !slices.Contains(peer.Args, mockKeychain) {
			t.Fatalf("a throwaway profile reached for the user's Keychain: %q", peer.Args)
		}
	}
	scoped, _ := m.Scheduling("/b")
	if len(scoped.Active) != 1 || scoped.Active[0].RunID != "run-b" || len(scoped.Waiting) != 0 {
		t.Fatalf("workspace observation leaked another project: %+v", scoped)
	}
	cancelQueued()
	cancelB()
	awaitBrowserFailure(t, ctx, second)
	awaitBrowserFailure(t, ctx, third)
	for _, directory := range []string{peerQueued.Directory, peerB.Directory} {
		if _, err := os.Stat(directory); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("temporary profile survived cancellation: %s, %v", directory, err)
		}
	}
	snapshot, _ = m.Scheduling("")
	if len(snapshot.Active) != 0 || len(snapshot.Waiting) != 0 {
		t.Fatalf("browser slots leaked: %+v", snapshot)
	}
}

func TestSharedProfileExcludesOnlyItsOwnerAndCloseDrains(t *testing.T) {
	m, listener, ctx := resourceBrowser(t)
	if err := m.CreateProfile(Profile{Name: "fixture", Origins: []string{"https://fixture.example"}}); err != nil {
		t.Fatal(err)
	}
	if err := m.MarkReady("fixture"); err != nil {
		t.Fatal(err)
	}
	a, cancelA := context.WithCancel(ctx)
	defer cancelA()
	first := make(chan error, 1)
	go func() {
		_, err := m.Read(a, Request{URL: "https://fixture.example", Profile: "fixture", Workspace: "/a"})
		first <- err
	}()
	peerA := acceptResourcePeer(t, listener)
	second := make(chan error, 1)
	go func() {
		_, err := m.Read(ctx, Request{URL: "https://fixture.example", Profile: "fixture", Workspace: "/b"})
		second <- err
	}()
	awaitBrowserSchedule(t, ctx, m, func(s admission.Snapshot) bool {
		return len(s.Waiting) == 1 && s.Waiting[0].Reason == "profile_busy"
	})
	otherManager := New(m.root)
	defer otherManager.Close()
	otherManager.allowLocal = true
	if _, err := otherManager.Read(ctx, Request{URL: "https://fixture.example", Profile: "fixture", Workspace: "/other"}); !errors.Is(err, ErrProfileBusy) {
		t.Fatalf("filesystem profile lock was bypassed: %v", err)
	}
	snapshot, _ := otherManager.Scheduling("")
	if len(snapshot.Active) != 0 {
		t.Fatal("foreign profile lock failure leaked a slot")
	}
	third := make(chan error, 1)
	go func() {
		_, err := m.Observe(ctx, HTMLRequest{HTML: "fresh", Width: 800, Height: 600, Workspace: "/c"})
		third <- err
	}()
	peerC := acceptResourcePeer(t, listener)
	if peerC.Directory == peerA.Directory {
		t.Fatal("offline observation used the named profile")
	}
	cancelA()
	awaitBrowserFailure(t, ctx, first)
	peerB := acceptResourcePeer(t, listener)
	if peerB.Directory != peerA.Directory {
		t.Fatal("profile waiter did not use the selected owned profile")
	}
	if slices.Contains(peerA.Args, mockKeychain) || slices.Contains(peerB.Args, mockKeychain) || !slices.Contains(peerC.Args, mockKeychain) {
		t.Fatalf("only the sign-in profile keeps the real Keychain: %q, %q, %q", peerA.Args, peerB.Args, peerC.Args)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	awaitBrowserFailure(t, ctx, second)
	awaitBrowserFailure(t, ctx, third)
	snapshot, _ = m.Scheduling("")
	if len(snapshot.Active) != 0 || len(snapshot.Waiting) != 0 {
		t.Fatalf("Close left browser resources: %+v", snapshot)
	}
	unlock, err := lockProfile(filepath.Dir(peerB.Directory))
	if err != nil {
		t.Fatalf("Close retained profile lock: %v", err)
	}
	if err := unlock(); err != nil {
		t.Fatal(err)
	}
}

func TestPagesLaunchOffTheUsersKeychain(t *testing.T) {
	m, listener, ctx := resourceBrowser(t)
	for i, request := range []OpenRequest{
		{URL: "https://fixture.example"},
		{HTML: "<p>local</p>"},
		{URL: "http://127.0.0.1:8765/index.html", Dev: true},
	} {
		request.Workspace, request.RunID = "/a", fmt.Sprintf("run-%d", i)
		opening, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() {
			_, err := m.Open(opening, request)
			done <- err
		}()
		peer := acceptResourcePeer(t, listener)
		cancel()
		awaitBrowserFailure(t, ctx, done)
		if !slices.Contains(peer.Args, mockKeychain) || request.Dev != slices.Contains(peer.Args, devResolverRules) {
			t.Fatalf("page %+v launched with %q", request, peer.Args)
		}
	}
}

func TestBrowserLaunchFailureReleasesCapacityAndTemporaryDirectory(t *testing.T) {
	m, _, ctx := resourceBrowser(t)
	temporary := t.TempDir()
	t.Setenv("TMPDIR", temporary)
	config, err := m.Configuration()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(config.Executable); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Observe(ctx, HTMLRequest{HTML: "fixture", Width: 800, Height: 600, Workspace: "/a"}); err == nil {
		t.Fatal("missing executable reported success")
	}
	snapshot, _ := m.Scheduling("")
	if len(snapshot.Active) != 0 || len(snapshot.Waiting) != 0 || len(snapshot.Recent) == 0 {
		t.Fatalf("failed launch was not released and recorded: %+v", snapshot)
	}
	entries, err := os.ReadDir(temporary)
	if err != nil || len(entries) != 0 {
		t.Fatalf("failed launch retained temporary profile: %v, %v", entries, err)
	}
}
