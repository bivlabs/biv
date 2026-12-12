package browser

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func signinLockKeep(t *testing.T, root, origin, site string, ready bool) string {
	t.Helper()
	dir := filepath.Join(root, "profiles", signinProfile(origin))
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "data", "Cookies"), []byte("signed in"), 0600); err != nil {
		t.Fatal(err)
	}
	p := Profile{Name: signinProfile(origin), Origins: []string{origin}, Kept: true, Ready: ready, Site: site}
	if err := saveJSON(filepath.Join(dir, "profile.json"), p); err != nil {
		t.Fatal(err)
	}
	return dir
}

func signinLockMark(t *testing.T, data string, pid int) {
	t.Helper()
	if err := os.MkdirAll(data, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("host.test-"+strconv.Itoa(pid), filepath.Join(data, "SingletonLock")); err != nil {
		t.Fatal(err)
	}
}

func signinLockPIDs(t *testing.T) map[string]int {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "/usr/bin/true")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return map[string]int{"live": os.Getpid(), "exited": cmd.ProcessState.Pid()}
}

func signinLockExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func TestSigninForgetEverySiteUnderOneName(t *testing.T) {
	root := t.TempDir()
	www := signinLockKeep(t, root, "https://www.one.test", "one.test", true)
	app := signinLockKeep(t, root, "https://app.one.test", "one.test", true)
	two := signinLockKeep(t, root, "https://two.test", "two.test", true)
	m := New(root)
	t.Cleanup(func() { _ = m.Close() })
	forgotten, err := m.ForgetSite("ws", "r", "one.test")
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(forgotten, func(a, b KeptSite) int { return strings.Compare(a.Origin, b.Origin) })
	if want := []KeptSite{{"one.test", "https://app.one.test"}, {"one.test", "https://www.one.test"}}; !slices.Equal(forgotten, want) {
		t.Fatalf("forgot %v", forgotten)
	}
	if signinLockExists(www) || signinLockExists(app) || !signinLockExists(two) {
		t.Fatalf("www %t, app %t, two %t", signinLockExists(www), signinLockExists(app), signinLockExists(two))
	}
	if sites, err := m.KeptSites(); err != nil || !slices.Equal(sites, []KeptSite{{"two.test", "https://two.test"}}) {
		t.Fatalf("left %v %v", sites, err)
	}
}

func TestSigninStartLeavesFoldersAWindowStillRunsOn(t *testing.T) {
	for state, pid := range signinLockPIDs(t) {
		t.Run(state, func(t *testing.T) {
			live := state == "live"
			root := t.TempDir()
			shared := filepath.Join(root, "biv")
			if err := os.MkdirAll(filepath.Join(shared, "Default"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(shared, "Default", "Cookies"), []byte("signed in"), 0600); err != nil {
				t.Fatal(err)
			}
			signinLockMark(t, shared, pid)
			pending := signinLockKeep(t, root, "https://new.test", "new.test", false)
			signinLockMark(t, filepath.Join(pending, "data"), pid)
			kept := signinLockKeep(t, root, "https://one.test", "one.test", true)
			m := New(root)
			err := m.ClearShared()
			if errors.Is(err, errSigninWindowOpen) != live || !live && err != nil {
				t.Fatalf("clear: %v", err)
			}
			if signinLockExists(filepath.Join(shared, "Default", "Cookies")) != live || signinLockExists(pending) != live || !signinLockExists(kept) {
				t.Fatalf("shared %t, pending %t, kept %t", signinLockExists(filepath.Join(shared, "Default", "Cookies")), signinLockExists(pending), signinLockExists(kept))
			}
			if err := m.Close(); err != nil {
				t.Fatalf("close with a sign-in window open: %v", err)
			}
		})
	}
}

func TestSigninForgetRefusesWhileItsWindowRuns(t *testing.T) {
	for state, pid := range signinLockPIDs(t) {
		t.Run(state, func(t *testing.T) {
			live := state == "live"
			ctx := signinContext(t)
			m, _, root := signinManager(t, &signinScript{})
			if _, err := signinOpen(ctx, m, "r", "https://two.test/", SiteAccess{}); err != nil {
				t.Fatal(err)
			}
			dir := signinLockKeep(t, root, "https://one.test", "one.test", true)
			signinLockMark(t, filepath.Join(dir, "data"), pid)
			forgotten, err := m.ForgetSite("ws", "r", "one.test")
			m.pagesMu.Lock()
			open := m.pages[pageKey("ws", "r")] != nil
			m.pagesMu.Unlock()
			if errors.Is(err, errSigninWindowOpen) != live || !live && (err != nil || len(forgotten) != 1) {
				t.Fatalf("forget: %v %v", forgotten, err)
			}
			if signinLockExists(dir) != live || open != live {
				t.Fatalf("folder %t, own page open %t", signinLockExists(dir), open)
			}
		})
	}
}

func TestSigninHandoffDropsANewFolderNotKept(t *testing.T) {
	errAsked := errors.New("question failed")
	for _, tc := range []struct {
		name       string
		windowOpen bool
	}{{"QuestionFailed", false}, {"WindowStaysOpen", true}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := signinContext(t)
			m, _, root := signinManager(t, &signinScript{})
			done := make(chan struct{})
			exited := make(chan struct{})
			m.owner = ownerWindows{
				start: func(*exec.Cmd) (ownerProcess, error) { return ownerProcess{42, done}, nil },
				terminate: func(context.Context, int) error {
					if !tc.windowOpen {
						close(done)
					}
					return nil
				},
				wait: func(_ context.Context, p ownerProcess) bool {
					select {
					case <-p.done:
						return true
					default:
						return false
					}
				},
				signinExited: func() { close(exited) },
			}
			origin := "https://one.test"
			profile := filepath.Join(root, "profiles", signinProfile(origin))
			if _, err := signinOpen(ctx, m, "r", origin+"/login", SiteAccess{}); err != nil {
				t.Fatal(err)
			}
			_, err := m.KeepSite(ctx, "ws", "r", "", "Keep it.", func(context.Context, string) (bool, error) {
				if tc.windowOpen {
					return true, nil
				}
				return false, errAsked
			})
			if !tc.windowOpen {
				if !errors.Is(err, errAsked) || signinLockExists(profile) {
					t.Fatalf("handoff %v, folder left %t", err, signinLockExists(profile))
				}
				return
			}
			if !errors.Is(err, errWindowOpen) || !signinLockExists(profile) {
				t.Fatalf("handoff %v, folder kept while its window runs %t", err, signinLockExists(profile))
			}
			close(done)
			select {
			case <-exited:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if signinLockExists(profile) {
				t.Fatal("a new folder stayed after its window exited")
			}
		})
	}
}

func TestSigninManagerCloseEmptiesTheSharedFolder(t *testing.T) {
	for state, pid := range signinLockPIDs(t) {
		t.Run(state, func(t *testing.T) {
			live := state == "live"
			root := t.TempDir()
			cookies := filepath.Join(root, "biv", "Default", "Cookies")
			apps := filepath.Join(root, "biv", "workspace-0a1b", "Cookies")
			for _, path := range []string{cookies, apps} {
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("signed in"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			signinLockMark(t, filepath.Join(root, "biv"), pid)
			if err := New(root).Close(); err != nil {
				t.Fatal(err)
			}
			if signinLockExists(cookies) != live || !signinLockExists(apps) {
				t.Fatalf("session sign-in %t, apps %t", signinLockExists(cookies), signinLockExists(apps))
			}
		})
	}
}

func TestSigninLockPID(t *testing.T) {
	for target, want := range map[string]int{"host.test-42": 42, "my-mac.local-7": 7, "host": 0, "host-": 0, "host-x": 0, "host-0": 0} {
		if pid, ok := signinLockPID(target); ok != (want > 0) || ok && pid != want {
			t.Fatalf("%q: %d %t", target, pid, ok)
		}
	}
}
