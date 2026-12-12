package loginstart

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type fakeLaunchctl struct {
	loaded bool
	calls  []string
}

func (f *fakeLaunchctl) run(_ context.Context, args ...string) error {
	f.calls = append(f.calls, strings.Join(args, " "))
	switch args[0] {
	case "print":
		if !f.loaded {
			return errors.New("not loaded")
		}
	case "bootstrap":
		f.loaded = true
	case "bootout":
		if !f.loaded {
			return errors.New("not loaded")
		}
		f.loaded = false
	}
	return nil
}

func (f *fakeLaunchctl) count(verb string) int {
	return len(slices.DeleteFunc(slices.Clone(f.calls), func(c string) bool { return !strings.HasPrefix(c, verb+" ") }))
}

func newFakeLaunchd(t *testing.T) (*launchd, *fakeLaunchctl) {
	t.Helper()
	f := &fakeLaunchctl{}
	return &launchd{agents: filepath.Join(t.TempDir(), "LaunchAgents"), uid: 501, run: f.run}, f
}

func testJob(t *testing.T) Job {
	t.Helper()
	dir := t.TempDir()
	return Job{Executable: filepath.Join(dir, ".biv", "bin", "biv-core"), Directory: filepath.Join(dir, ".biv", "core")}
}

func agentKeys(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var doc struct {
		Dict struct {
			Items []struct {
				XMLName xml.Name
				Value   string   `xml:",chardata"`
				Strings []string `xml:"string"`
			} `xml:",any"`
		} `xml:"dict"`
	}
	if err := xml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	keys := map[string]any{}
	items := doc.Dict.Items
	for i := 0; i+1 < len(items); i += 2 {
		if items[i].XMLName.Local != "key" {
			t.Fatalf("item %d is %s, not a key", i, items[i].XMLName.Local)
		}
		switch v := items[i+1]; v.XMLName.Local {
		case "string":
			keys[items[i].Value] = v.Value
		case "true":
			keys[items[i].Value] = true
		case "array":
			keys[items[i].Value] = v.Strings
		default:
			t.Fatalf("unexpected value %s", v.XMLName.Local)
		}
	}
	return keys
}

func TestInstallTwiceRegistersOnceAndStartsOnlyAtLogin(t *testing.T) {
	l, f := newFakeLaunchd(t)
	job := testJob(t)
	ctx := t.Context()
	if state, err := l.State(ctx, job); err != nil || state != Off {
		t.Fatal(state, err)
	}
	if changed, err := l.Install(ctx, job); err != nil || !changed {
		t.Fatal(changed, err)
	}
	first, err := os.ReadFile(l.path())
	if err != nil {
		t.Fatal(err)
	}
	if changed, err := l.Install(ctx, job); err != nil || changed {
		t.Fatal("second install changed", changed, err)
	}
	again, err := os.ReadFile(l.path())
	if err != nil || !bytes.Equal(first, again) {
		t.Fatal("the agent changed", err)
	}
	if f.count("bootstrap") != 1 || f.count("bootout") != 0 || !slices.Contains(f.calls, "bootstrap gui/501 "+l.path()) {
		t.Fatal(f.calls)
	}
	if state, err := l.State(ctx, job); err != nil || state != On {
		t.Fatal(state, err)
	}
	info, err := os.Stat(l.path())
	if err != nil || info.Mode().Perm() != 0o644 || filepath.Base(l.path()) != "dev.biv.core.plist" {
		t.Fatal(info, err)
	}
	log := filepath.Join(job.Directory, "login-start.log")
	want := map[string]any{"Label": "dev.biv.core", "ProgramArguments": []string{job.Executable, "--data-dir", job.Directory, "start"},
		"RunAtLoad": true, "ProcessType": "Background", "AbandonProcessGroup": true, "StandardOutPath": log, "StandardErrorPath": log}
	got := agentKeys(t, first)
	if len(got) != len(want) {
		t.Fatalf("agent keys %v", got)
	}
	for key, value := range want {
		if args, ok := value.([]string); ok {
			if !slices.Equal(got[key].([]string), args) {
				t.Fatal(key, got[key])
			}
		} else if got[key] != value {
			t.Fatal(key, got[key])
		}
	}
}

func TestInstallReplacesAnotherJob(t *testing.T) {
	l, f := newFakeLaunchd(t)
	old, job := testJob(t), testJob(t)
	ctx := t.Context()
	if _, err := l.Install(ctx, old); err != nil {
		t.Fatal(err)
	}
	if state, err := l.State(ctx, job); err != nil || state != Stale {
		t.Fatal(state, err)
	}
	if changed, err := l.Install(ctx, job); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if f.count("bootout") != 1 || f.count("bootstrap") != 2 {
		t.Fatal(f.calls)
	}
	if state, err := l.State(ctx, job); err != nil || state != On {
		t.Fatal(state, err)
	}
}

func TestRemoveUnloadsAndDeletesTheAgent(t *testing.T) {
	l, f := newFakeLaunchd(t)
	job := testJob(t)
	ctx := t.Context()
	if _, err := l.Install(ctx, job); err != nil {
		t.Fatal(err)
	}
	if changed, err := l.Remove(ctx); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if _, err := os.Stat(l.path()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("agent left behind", err)
	}
	if changed, err := l.Remove(ctx); err != nil || changed {
		t.Fatal("second remove changed", changed, err)
	}
	if f.loaded || f.count("bootout") != 1 {
		t.Fatal(f.calls)
	}
	if state, err := l.State(ctx, job); err != nil || state != Off {
		t.Fatal(state, err)
	}
}
