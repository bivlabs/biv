package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/turnpolicy"
	"github.com/bivlabs/biv/core/internal/provider"
)

type projectLimitsBackend struct {
	mu      sync.Mutex
	pending []provider.ToolCall
	systems []string
	offered []string
}

func (b *projectLimitsBackend) Complete(_ context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.systems = append(b.systems, in.System)
	if b.offered == nil {
		for _, tool := range in.Tools {
			b.offered = append(b.offered, tool.Name)
		}
	}
	if in.Messages[len(in.Messages)-1].Role == provider.User && b.pending != nil {
		calls := b.pending
		b.pending = nil
		return provider.Turn{ToolCalls: calls}, nil
	}
	return provider.Turn{Text: "Done."}, nil
}

func (*projectLimitsBackend) Get(_ context.Context, _ provider.Name, mode provider.AuthMode) (provider.Credential, error) {
	return provider.Credential{Mode: mode, AccessToken: "fixture"}, nil
}
func (*projectLimitsBackend) BeginOAuth(string) (provider.Login, error) {
	return provider.Login{}, provider.ErrInvalidInput
}
func (*projectLimitsBackend) ExchangeOAuth(context.Context, provider.Login, string) (provider.Credential, error) {
	return provider.Credential{}, provider.ErrInvalidInput
}
func (*projectLimitsBackend) RefreshOAuth(context.Context, provider.Credential) (provider.Credential, error) {
	return provider.Credential{}, provider.ErrInvalidInput
}

func (b *projectLimitsBackend) seen() (systems, offered []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.systems), slices.Clone(b.offered)
}

func projectLimitsWorkspace(t *testing.T) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(workspace))
	if err := os.WriteFile(filepath.Join(workspace, "notes.txt"), []byte("existing\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return workspace
}

func projectLimitsEngine(t *testing.T, b *projectLimitsBackend) *Engine {
	t.Helper()
	e, err := newTestEngine(t, t.Context(), Config{Directory: t.TempDir(), Credentials: b,
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: b}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	return e
}

func projectLimitsTurn(t *testing.T, e *Engine, workspace, id string) {
	t.Helper()
	r, err := ParseRequest(Request{RequestID: id, Provider: provider.OpenAI, Auth: provider.APIKey, Model: "fixture",
		Prompt: "Write down how to work in this project.", Mode: "work", Workspace: workspace,
		MaxTokens: 100, MaxTurns: 2, Timeout: 10, AllowWrite: true, Loop: LoopRequest{Version: 1}})
	if err != nil {
		t.Fatal(err)
	}
	run, err := e.Submit(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	for {
		state, _, changed, err := e.Snapshot(run.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		if state.State != Running {
			if state.State != Completed {
				t.Fatalf("turn %s: %s %s", id, state.State, state.Error)
			}
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("turn %s did not end", id)
		case <-changed:
		}
	}
}

func projectLimitsCall(t *testing.T, id, name string, args map[string]any) provider.ToolCall {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return provider.ToolCall{ID: id, Name: name, Arguments: raw}
}

func TestProjectLimitsSentenceNamesWhatTheTurnUses(t *testing.T) {
	_, voice, ok := strings.Cut(turnpolicy.InteractiveInstructions, "\n\nVoice:\n")
	if !ok {
		t.Fatal("the loop text has no Voice section")
	}
	b := &projectLimitsBackend{}
	projectLimitsTurn(t, projectLimitsEngine(t, b), projectLimitsWorkspace(t), "offer")
	_, offered := b.seen()
	if !strings.Contains(voice, instructionsFile) {
		t.Errorf("the Voice section does not name %s", instructionsFile)
	}
	for _, name := range []string{"write_file", "append_file", "edit_file"} {
		if !slices.Contains(offered, name) || !strings.Contains(voice, name) {
			t.Errorf("%s: offered %t, named %t", name, slices.Contains(offered, name), strings.Contains(voice, name))
		}
	}
}

func TestProjectLimitsFileIsReadOnTheNextTurn(t *testing.T) {
	const limits = "## How Biv works here\n- Reports put the totals first.\n"
	brief := `{"kind":"change","scale":"small_change","goal":"update","for_whom":"owner","done_when":["visible"],"files_estimate":1,"plan_page":""}`
	for _, tc := range []struct{ name, existing string }{
		{"new file", ""},
		{"the person's file", "Keep 한글.\r\nUse tabs.\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workspace := projectLimitsWorkspace(t)
			path := filepath.Join(workspace, instructionsFile)
			want := limits
			write := projectLimitsCall(t, "write", "write_file", map[string]any{"path": instructionsFile, "content": limits})
			if tc.existing != "" {
				if err := os.WriteFile(path, []byte(tc.existing), 0o600); err != nil {
					t.Fatal(err)
				}
				sum := sha256.Sum256([]byte(tc.existing))
				want = tc.existing + "\n" + limits
				write = projectLimitsCall(t, "append", "append_file", map[string]any{"path": instructionsFile,
					"content": "\n" + limits, "expected_sha256": hex.EncodeToString(sum[:])})
			}
			b := &projectLimitsBackend{pending: []provider.ToolCall{{ID: "brief", Name: "set_brief", Arguments: json.RawMessage(brief)}, write}}
			e := projectLimitsEngine(t, b)
			projectLimitsTurn(t, e, workspace, "write-down")
			got, err := os.ReadFile(path)
			if err != nil || string(got) != want || !bytes.HasPrefix(got, []byte(tc.existing)) {
				t.Fatalf("file holds %q, %v; want %q", got, err, want)
			}
			sections, err := workspaceInstructions(workspace, true)
			if err != nil {
				t.Fatal(err)
			}
			if len(sections) != 1 || sections[0].file.Path != instructionsFile || sections[0].file.Status != "loaded" ||
				sections[0].body != want {
				t.Fatalf("the reader returns %+v", sections)
			}
			before, _ := b.seen()
			projectLimitsTurn(t, e, workspace, "next-turn")
			systems, _ := b.seen()
			if len(systems) <= len(before) {
				t.Fatal("the next turn made no model call")
			}
			if strings.Contains(before[0], sections[0].text) || strings.Count(systems[len(before)], sections[0].text) != 1 {
				t.Fatalf("written turn holds the file %t; next turn holds it %d times",
					strings.Contains(before[0], sections[0].text), strings.Count(systems[len(before)], sections[0].text))
			}
		})
	}
}
