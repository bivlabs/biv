package core_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/ext/runtimes"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestExecutionPathFindsBivsPythonAfterThePersonsOwn(t *testing.T) {
	pin, ok := runtimes.PinnedPython()
	if !ok {
		t.Skip("no Python is pinned for this computer")
	}
	data := t.TempDir()
	version := filepath.Join(data, "runtimes", "python", pin.Version)
	binary := filepath.Join(version, filepath.FromSlash(pin.Member))
	pathCommand(t, filepath.Dir(binary), filepath.Base(binary), "biv-python")
	if err := os.Symlink(filepath.Base(binary), filepath.Join(filepath.Dir(binary), "python3")); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{".complete": pin.SHA256, ".member": fmt.Sprintf("%x", sha256.Sum256(body))} {
		if err := os.WriteFile(filepath.Join(version, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	own, none := t.TempDir(), t.TempDir()
	pathCommand(t, own, "python3", "own-python")
	adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if in.Messages[len(in.Messages)-1].Role == provider.ToolRole {
			return provider.Turn{Text: "done"}, nil
		}
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "calc", Name: "run_command",
			Arguments: json.RawMessage(`{"argv":["python3"]}`)}}}, nil
	}}
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: data, Credentials: credentials{},
		Backends:     map[provider.Name]provider.Backend{provider.OpenAI: adapter},
		SystemPython: &runtimes.PythonLookup{Folders: []string{t.TempDir()}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	bin := filepath.Dir(binary)
	for _, tc := range []struct{ name, path, output string }{
		{"none of its own", none, "biv-python"},
		{"its own first", own, "own-python"},
	} {
		t.Setenv("PATH", tc.path)
		input := request(t)
		input.AllowExec, input.RequestID = true, "python-"+tc.name
		run, err := engine.Submit(t.Context(), input)
		if err != nil {
			t.Fatal(err)
		}
		assertPathCommand(t, engine, run, tc.path+string(os.PathListSeparator)+bin, tc.output)
	}
}
