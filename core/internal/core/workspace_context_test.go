package core_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestModelLearnsTheWorkspaceAndItsGitWorkTree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	input := request(t)
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(input.Workspace))
	if output, err := exec.Command("git", "-C", input.Workspace, "init", "-q", "-b", "trunk-7f3").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, output)
	}
	sub := filepath.Join(input.Workspace, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	input.Workspace = sub
	received := make(chan string, 1)
	adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		received <- in.System
		return provider.Turn{Text: "done"}, nil
	}}
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("the run did not complete: %+v", final)
	}
	if system := <-received; !strings.Contains(system, sub) || !strings.Contains(system, "trunk-7f3") {
		t.Fatalf("the model was not told its workspace and git work tree:\n%s", system)
	}
}

func TestModelLearnsTodayInTheEngineTimeZone(t *testing.T) {
	clock := time.Date(2026, 3, 4, 20, 30, 0, 0, time.UTC)
	received := make(chan string, 1)
	adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		received <- in.System
		return provider.Turn{Text: "done"}, nil
	}}
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}, Clock: func() time.Time { return clock }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	run, err := engine.Submit(t.Context(), request(t))
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("the run did not complete: %+v", final)
	}
	want := "Today: " + clock.In(time.Local).Format("2006-01-02 (MST, -07:00)") + "."
	if system := <-received; !strings.Contains(system, want) {
		t.Fatalf("the model was not told %q:\n%s", want, system)
	}
}
