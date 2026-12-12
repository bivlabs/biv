package browser_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

type stepModel struct {
	provider.Backend
	turn func(provider.Input) (provider.Turn, error)
	end  func()
}

func (m *stepModel) EndRun(string) { m.end() }

func (m *stepModel) Complete(_ context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
	return m.turn(in)
}

type stepCredentials struct{}

func (stepCredentials) Get(_ context.Context, _ provider.Name, mode provider.AuthMode) (provider.Credential, error) {
	return provider.Credential{Mode: mode, AccessToken: "fixture"}, nil
}

func TestBrowserWindowAtModelStepBoundary(t *testing.T) {
	for _, tc := range []struct {
		name    string
		version int
		answer  bool
	}{{"attended", 1, false}, {"answer", 1, true}, {"legacy", 0, false}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			ws, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(ws, "page.html"), []byte("<p>check</p>"), 0600); err != nil {
				t.Fatal(err)
			}
			model := new(stepModel)
			e, err := activefixture.New(t, ctx, core.Config{Directory: t.TempDir(), Credentials: stepCredentials{},
				Backends: map[provider.Name]provider.Backend{provider.OpenAI: model}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := e.Close(); err != nil {
					t.Error(err)
				}
			})
			browser.InstallFakeWindowLaunch(t, e.Browser)
			model.end = func() {
				if s, _ := e.Browser.Scheduling(ws); tc.answer && len(s.Active) != 0 {
					t.Errorf("window still open after answer: %v", s.Active)
				}
			}
			turn := func(id, name, args string) (provider.Turn, error) {
				return provider.Turn{ToolCalls: []provider.ToolCall{{ID: id, Name: name, Arguments: json.RawMessage(args)}}}, nil
			}
			model.turn = func(in provider.Input) (provider.Turn, error) {
				last := in.Messages[len(in.Messages)-1]
				if last.IsError {
					return provider.Turn{}, fmt.Errorf("%s: %s", last.ToolCallID, last.Content)
				}
				sched, _ := e.Browser.Scheduling(ws)
				switch last.ToolCallID {
				case "":
					return turn("open", "browser_open", `{"path":"page.html"}`)
				case "open":
					if len(sched.Active) != 1 {
						return provider.Turn{}, fmt.Errorf("page missing after open")
					}
					if tc.answer {
						return provider.Turn{Text: "Done."}, nil
					}
					if tc.version == 0 {
						if _, err := e.Browser.Open(ctx, browser.OpenRequest{Workspace: ws, RunID: in.RunID, Visible: true, HTML: "check"}); err != nil {
							return provider.Turn{}, err
						}
					}
					return provider.Turn{ToolCalls: []provider.ToolCall{
						{ID: "mixed-read", Name: "read_file", Arguments: json.RawMessage(`{"path":"page.html"}`)},
						{ID: "snapshot", Name: "browser_snapshot", Arguments: json.RawMessage(`{}`)},
					}}, nil
				case "snapshot":
					return turn("read", "read_file", `{"path":"page.html"}`)
				case "read":
					wantWindow := tc.version == 0
					if (len(sched.Active) == 1) != wantWindow {
						return provider.Turn{}, fmt.Errorf("after non-browser step: active=%v", sched.Active)
					}
					return provider.Turn{Text: "Done."}, nil
				default:
					return provider.Turn{}, fmt.Errorf("unexpected result: %s", last.ToolCallID)
				}
			}
			run, err := e.Submit(ctx, core.Request{RequestID: "window", Workspace: ws, Mode: "work", Prompt: "Inspect page.html.",
				Provider: provider.OpenAI, Auth: provider.APIKey, Model: "fixture", MaxTurns: 4, Loop: core.LoopRequest{Version: tc.version},
				Browser: &browser.Policy{Caller: "fixture", Priority: "interactive", MaxReads: 4, Modes: []string{"local"}}})
			if err != nil {
				t.Fatal(err)
			}
			for {
				current, changed, err := e.Status(run.ID)
				if err != nil || current.State != core.Running {
					if err != nil || current.State != core.Completed {
						t.Fatalf("run: %s, %s, %v", current.State, current.Error, err)
					}
					break
				}
				select {
				case <-changed:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
		})
	}
}
