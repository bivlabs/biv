package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestBrowserSigninsOfferedOnlyInAttendedWork(t *testing.T) {
	q := Request{Mode: "work", Loop: LoopRequest{Version: 1}, Browser: &browser.Policy{Modes: []string{"fresh"}}}
	offered := func(q Request) bool {
		return slices.ContainsFunc(browserDefinitions(q), func(d provider.Tool) bool { return d.Name == "browser_signins" })
	}
	unattended, legacy, plan := q, q, q
	unattended.Unattended, legacy.Loop.Version, plan.Mode = true, 0, "plan"
	if !offered(q) || offered(unattended) || offered(legacy) || offered(plan) {
		t.Fatal("browser_signins offered outside an attended loop Work run")
	}
}

func signinsJournal(t *testing.T, e *Engine, run Run) (*journal, string) {
	t.Helper()
	path := filepath.Join(e.config.Directory, string(run.ID)+".jsonl")
	j, err := openJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := j.close(); err != nil {
			t.Error(err)
		}
	})
	if err := j.append(Event{Kind: "admitted", Run: &run}); err != nil {
		t.Fatal(err)
	}
	return j, path
}

func TestBrowserSigninsByWordsThroughTheGate(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	secret := "pw-" + hex.EncodeToString(raw)
	for _, unattended := range []bool{false, true} {
		e := quarantineToolEngine(t)
		ws := t.TempDir()
		q := Request{Workspace: ws, Mode: "work", Unattended: unattended, Loop: LoopRequest{Version: 1, Reads: 8},
			Browser: &browser.Policy{Caller: "fixture", Modes: []string{"fresh"}, MaxReads: 16}}
		run := Run{ID: "signins", SessionID: "signins", SessionIndex: 1, State: Running, Request: q}
		j, path := signinsJournal(t, e, run)
		e.runs[run.ID] = &activeRun{ctx: ctx, journal: j}
		store := filepath.Join(e.config.Directory, "browser", "profiles", "site-fixture")
		site := browser.KeptSite{Site: "one.test", Origin: "https://www.one.test"}
		other := browser.KeptSite{Site: "one.test", Origin: "https://app.one.test"}
		e.browserPorts = &browserPorts{signins: signinPorts{
			handoff: func(context.Context, string, string, string, func(context.Context, string) (bool, error)) (browser.HandoffResult, error) {
				return browser.HandoffResult{Notice: "The user chose Continue.", SessionOnly: site.Origin}, nil
			},
			keep: func(_ context.Context, workspace, runID, said, _ string, ask func(context.Context, string) (bool, error)) (browser.HandoffResult, error) {
				if workspace != ws || runID != string(run.ID) || said != "one.test" || ask == nil {
					t.Errorf("keep %s %s %q", workspace, runID, said)
				}
				if err := os.MkdirAll(store, 0700); err != nil {
					return browser.HandoffResult{}, err
				}
				return browser.HandoffResult{Notice: "The user chose Continue.", Kept: &site}, os.WriteFile(filepath.Join(store, "Cookies"), []byte(secret), 0600)
			},
			list: func() ([]browser.KeptSite, error) {
				if _, err := os.Stat(store); errors.Is(err, os.ErrNotExist) {
					return []browser.KeptSite{}, nil
				}
				return []browser.KeptSite{site}, nil
			},
			forget: func(_, _, said string) ([]browser.KeptSite, error) {
				if said != "one.test" {
					return nil, browser.ErrNoSignin
				}
				return []browser.KeptSite{site, other}, os.RemoveAll(store)
			},
		}}
		r, x := e.runExecutor(ctx, j, run, q)
		b, err := r.bindOffer(ctx, x, j, &contextState{})
		if err != nil {
			t.Fatal(err)
		}
		var outputs []string
		invoke := func(id, name, args string) (string, error) {
			res, err := b.invoke(ctx, provider.ToolCall{ID: id, Name: name, Arguments: json.RawMessage(args)}, nil)
			outputs = append(outputs, res.Output)
			return res.Output, err
		}
		if unattended {
			out, err := invoke("keep", "browser_signins", `{"action":"list"}`)
			var refusal struct{ Refused string }
			if err == nil || json.Unmarshal([]byte(out), &refusal) != nil || refusal.Refused != "not_available" {
				t.Fatalf("unattended browser_signins: %s %v", out, err)
			}
			continue
		}
		var kept browser.HandoffResult
		var listed struct{ Sites []browser.KeptSite }
		var forgotten struct{ Forgotten []browser.KeptSite }
		for _, step := range []struct {
			id, name, args string
			into           any
		}{
			{"keep", "browser_signins", `{"action":"keep","site":"one.test","reason":"Stay signed in."}`, &kept},
			{"list", "browser_signins", `{"action":"list"}`, &listed},
			{"forget", "browser_signins", `{"action":"forget","site":"one.test"}`, &forgotten},
			{"handoff", "browser_handoff", `{"reason":"Sign in."}`, nil},
		} {
			out, err := invoke(step.id, step.name, step.args)
			if err != nil || step.into != nil && json.Unmarshal([]byte(out), step.into) != nil {
				t.Fatalf("%s: %s %v", step.id, out, err)
			}
		}
		if kept.Kept == nil || *kept.Kept != site || !slices.Equal(listed.Sites, []browser.KeptSite{site}) || !slices.Equal(forgotten.Forgotten, []browser.KeptSite{site, other}) {
			t.Fatalf("keep %+v, list %+v, forget %+v", kept.Kept, listed.Sites, forgotten.Forgotten)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var notices []string
		actions := 0
		for line := range bytes.SplitSeq(bytes.TrimSpace(data), []byte("\n")) {
			var ev Event
			if err := json.Unmarshal(line, &ev); err != nil {
				t.Fatal(err)
			}
			if ev.Kind == "computer_notice" && ev.Computer != nil {
				notices = append(notices, ev.Computer.Event+" "+ev.Computer.Subject)
			}
			if ev.Kind == "question_requested" {
				t.Fatal("browser_signins asked a question of its own")
			}
			if ev.BrowserAction != nil && ev.BrowserAction.Action == "signins" {
				actions++
			}
		}
		want := []string{"signin_kept " + site.Origin, "signin_forgotten " + site.Origin, "signin_forgotten " + other.Origin, "signin_session " + site.Origin}
		if !slices.Equal(notices, want) || actions != 3 {
			t.Fatalf("notices %v, signins actions %d", notices, actions)
		}
		if strings.Contains(strings.Join(outputs, "\n"), secret) {
			t.Fatal("secret in a tool result")
		}
		err = filepath.WalkDir(e.config.Directory, func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			data, err := os.ReadFile(p)
			if err == nil && bytes.Contains(data, []byte(secret)) {
				t.Errorf("secret left in %s", p)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestEngineStartClearsSharedBrowserWindow(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	shared := filepath.Join(dir, "browser", "biv", "Default", "Cookies")
	kept := filepath.Join(dir, "browser", "profiles", "site-0a1b2c3d4e5f6a7b", "data", "Cookies")
	for _, path := range []string{shared, kept} {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("signed in"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	e, err := newTestEngine(t, t.Context(), Config{Directory: dir})
	if err != nil {
		t.Fatal(err)
	}
	_, sharedErr := os.Stat(shared)
	_, keptErr := os.Stat(kept)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(sharedErr, os.ErrNotExist) {
		t.Fatalf("shared window sign-in survived a restart: %v", sharedErr)
	}
	if keptErr != nil {
		t.Fatalf("kept sign-in lost at start: %v", keptErr)
	}
}

func TestEngineStartsWhenSharedBrowserWindowStays(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	stuck := filepath.Join(dir, "browser", "biv", "Default")
	if err := os.MkdirAll(stuck, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stuck, "Cookies"), []byte("signed in"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(stuck, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(stuck, 0700) })
	var log bytes.Buffer
	e, err := newTestEngine(t, t.Context(), Config{Directory: dir, Log: &log})
	if err != nil {
		t.Fatalf("Biv Core did not start: %v", err)
	}
	_, stayed := os.Stat(filepath.Join(stuck, "Cookies"))
	if err := os.Chmod(stuck, 0700); err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if stayed != nil || log.Len() == 0 {
		t.Fatalf("stayed: %v, logged %d bytes", stayed, log.Len())
	}
}
