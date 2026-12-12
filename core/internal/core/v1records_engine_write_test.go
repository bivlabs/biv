package core_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/saidfixture"
)

func v1RecordsWriteEngine(t *testing.T) {
	t.Setenv("PATH", "/usr/bin:/bin:/usr/sbin:/sbin")
	t.Setenv("TMPDIR", "/tmp")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	ws := v1RecordsWorkspace
	if err := os.MkdirAll(ws, 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(filepath.Dir(ws)); err != nil {
			t.Error(err)
		}
	})
	graph, err := json.Marshal(core.GraphRequest{RequestID: "v1-graph", Nodes: []core.GraphNode{goalNode("scan", "plan", false)}})
	if err != nil {
		t.Fatal(err)
	}
	model := &v1RecordsModel{blocked: make(chan struct{}), graph: graph}
	dir := filepath.Join(t.TempDir(), "engine")
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: dir, PolicyRaceExitDelay: new(time.Duration), Control: goalFixtureAuthority(t),
		Credentials: credentials{}, Backends: map[provider.Name]provider.Backend{provider.OpenAI: model, provider.Anthropic: model},
		ModelConcurrency: core.ModelConcurrency{Total: 16, PerWorkspace: 16, PerAuthRoute: 16}})
	if err != nil {
		t.Fatal(err)
	}
	submit := func(prompt string, change func(*core.Request)) core.Run {
		t.Helper()
		input := core.Request{RequestID: strings.ReplaceAll(prompt, " ", "-"), Provider: provider.OpenAI, Auth: provider.APIKey,
			Model: "fixture", Prompt: prompt, Mode: "work", Workspace: ws, MaxTokens: 100, MaxTurns: 4, Timeout: 30}
		if change != nil {
			change(&input)
		}
		input, err := core.ParseRequest(input)
		if err != nil {
			t.Fatal(err)
		}
		run, err := engine.Submit(t.Context(), input)
		if err != nil {
			t.Fatalf("%s: %v", prompt, err)
		}
		return run
	}
	plain := completed(t, engine, submit("v1 plain", func(r *core.Request) { r.AllowWrite = true }).ID)
	completed(t, engine, submit("v1 fork", func(r *core.Request) {
		r.Fork = &core.ForkReference{RunID: plain.ID, Sequence: plain.Sequence}
	}).ID)
	loop := completed(t, engine, submit("v1 loop", func(r *core.Request) { r.Loop = core.LoopRequest{Version: 1} }).ID)
	completed(t, engine, submit("v1 unattended", func(r *core.Request) { r.Loop, r.Unattended = core.LoopRequest{Version: 1}, true }).ID)
	completed(t, engine, submit("v1 parent", func(r *core.Request) { r.Mode, r.MaxTasks, r.TaskTurns = "plan", 1, 2 }).ID)
	v1RecordsWriteOthers(t, engine, dir, loop, submit)
	goal := startGoalLead(t, engine, nil)
	waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.State == core.GoalHeld && g.Operation == nil })
	blocked := submit("v1 blocked", nil)
	<-model.blocked
	journal := filepath.Join("runs", string(blocked.ID)+".jsonl")
	crashed := filepath.Join(t.TempDir(), "crashed")
	if err := v1RecordsCopyFile(filepath.Join(dir, journal), filepath.Join(crashed, journal), 0600); err != nil {
		t.Fatal(err)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := newTestEngine(t, t.Context(), core.Config{Directory: crashed, Credentials: credentials{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
	v1RecordsWriteKinds(t, dir)
	said := saidfixture.Write(t, ws)
	conversations, err := filepath.Glob(filepath.Join(said, "runs", "*.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range conversations {
		if err := v1RecordsCopyFile(path, filepath.Join(dir, "runs", filepath.Base(path)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.RemoveAll(v1RecordsEngine); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	testBinary := fmt.Sprintf("%x", sha256.Sum256(binary))
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if d != nil && !d.IsDir() && filepath.Base(filepath.Dir(path)) == "policies" && d.Name() == testBinary {
			return nil
		}
		if err != nil || d.IsDir() || strings.HasPrefix(d.Name(), "state.sqlite") || strings.HasSuffix(d.Name(), "lock") || d.Type()&fs.ModeSocket != 0 {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if rel == journal {
			path = filepath.Join(crashed, journal)
		}
		mode := os.FileMode(0644)
		if info, err := d.Info(); err == nil && info.Mode()&0100 != 0 {
			mode = 0755
		}
		return v1RecordsCopyFile(path, filepath.Join(v1RecordsEngine, rel), mode)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func v1RecordsCopyFile(from, to string, mode os.FileMode) error {
	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0755); err != nil {
		return err
	}
	return os.WriteFile(to, data, mode)
}
