package gate

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

func TestGuardedReadBindsEffectiveCall(t *testing.T) {
	const safe = `{"path":"ordinary"}`
	const effective = `{ "path" : ".netrc" }`
	for _, tc := range []struct {
		name, args, trace string
	}{
		{"ordinary", safe, "pre validate assess record:run run post"},
		{"transformed", effective, "pre validate assess record:ask wait:credential_access assess run post"},
		{"replaced", effective, "pre validate assess record:ask wait:credential_access assess"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			for _, name := range []string{"ordinary", ".netrc", "replacement"} {
				if err := os.WriteFile(filepath.Join(home, name), []byte(name), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			ex := tools.Executor{Workspace: home}
			checkCall := func(c provider.ToolCall) {
				t.Helper()
				if c.ID != "read" || c.Name != "read_file" || string(c.Arguments) != tc.args {
					t.Fatalf("wrong effective call: %+v, arguments %s", c, c.Arguments)
				}
			}
			var targets []tools.ActionTarget
			var s trace
			g := s.wrap(t, Ports{
				Assess: func(ctx context.Context, c provider.ToolCall) tools.Assessment {
					checkCall(c)
					return ex.Assess(ctx, c)
				},
				RecordActions: func([]tools.Action, string, string) error { return nil },
				AwaitApproval: func(_ context.Context, c provider.ToolCall, d *tools.Danger) error {
					checkCall(c)
					bound, err := json.Marshal(struct {
						Workspace string            `json:"workspace"`
						ToolCall  provider.ToolCall `json:"tool_call"`
					}{home, c})
					path, pathErr := json.Marshal(home)
					want := `{"workspace":` + string(path) + `,"tool_call":{"id":"read","name":"read_file","arguments":{"path":".netrc"}}}`
					if err != nil || pathErr != nil || sha256.Sum256(bound) != sha256.Sum256([]byte(want)) {
						t.Fatalf("wrong approval binding: %s (%v, %v)", bound, err, pathErr)
					}
					targets = slices.Clone(d.Targets)
					if tc.name == "replaced" {
						return os.Rename(filepath.Join(home, "replacement"), filepath.Join(home, ".netrc"))
					}
					return nil
				},
				Run: func(ctx context.Context, c provider.ToolCall) (string, error) {
					checkCall(c)
					return workspaceBinding(t, ex).Execute(ctx, c)
				},
			})
			g.Pre = func(original json.RawMessage) json.RawMessage {
				s.add("pre")
				if string(original) != safe {
					t.Fatalf("unexpected model arguments %s", original)
				}
				return json.RawMessage(tc.args)
			}
			out, err := g.Invoke(t.Context(), Policy{ApprovalPolicy: "guarded"}, provider.ToolCall{ID: "read", Name: "read_file", Arguments: []byte(safe)})
			s.check(t, tc.trace)
			if tc.name == "replaced" {
				var r struct {
					Refused, Class, Summary string
					Targets                 []tools.ActionTarget
				}
				if !errors.Is(err, tools.ErrPermission) || json.Unmarshal([]byte(out.Output), &r) != nil ||
					r.Refused != "approval_target_changed" || r.Class != "credential_access" || r.Summary != "" ||
					len(targets) != 1 || !slices.Equal(r.Targets, targets) {
					t.Fatalf("changed target: %q %v", out.Output, err)
				}
			} else {
				want := "ordinary"
				if tc.name == "transformed" {
					want = ".netrc"
				}
				if err != nil || out.Output != want {
					t.Fatalf("read returned %q %v; want %q", out.Output, err, want)
				}
			}
		})
	}
}

func TestAskDoesNotOverrideExecutorGuard(t *testing.T) {
	call := provider.ToolCall{Name: "run_command", Arguments: []byte(`{"argv":["./absent-fixture","master.key"]}`)}
	for _, tc := range []struct{ policy, trace string }{
		{"ask", "pre validate goal assess record:ask wait:generic claim prepare run release post"},
		{"guarded", "pre validate goal assess record:run claim prepare run release post"},
	} {
		t.Run(tc.policy, func(t *testing.T) {
			ex := tools.Executor{Workspace: t.TempDir(), Policy: tools.Policy{Exec: true}}
			var s trace
			g := s.wrap(t, Ports{
				CheckGoal: func() error { return nil },
				Assess:    ex.Assess,
				RecordActions: func(actions []tools.Action, _, _ string) error {
					if len(actions) != 0 {
						t.Fatalf("blocked call classified: %+v", actions)
					}
					return nil
				},
				AwaitApproval: func(context.Context, provider.ToolCall, *tools.Danger) error { return nil },
				Claim:         func() (func(), error) { return func() {}, nil },
				PrepareCommand: func(ctx context.Context, c provider.ToolCall) (context.Context, provider.ToolCall, error) {
					s.add("prepare")
					return ctx, c, nil
				},
				Run: workspaceBinding(t, ex).Execute,
			})
			out, err := g.Invoke(t.Context(), Policy{ApprovalPolicy: tc.policy, AllowExec: true}, call)
			if out.Output != "" || !errors.Is(err, tools.ErrBlocked) {
				t.Errorf("executor returned %q %v", out.Output, err)
			}
			s.check(t, tc.trace)
		})
	}
}

func TestAskWorkspaceGrants(t *testing.T) {
	for _, tc := range []struct {
		names []string
		write bool
	}{
		{[]string{"write_file", "edit_file", "append_file"}, true},
		{[]string{"run_command", "process_start", "process_input", "process_cancel"}, false},
	} {
		for _, name := range tc.names {
			for _, grant := range []bool{true, false} {
				var s trace
				g := s.wrap(t, Ports{
					CheckGoal:     func() error { return nil },
					Assess:        func(context.Context, provider.ToolCall) tools.Assessment { return tools.Assessment{} },
					RecordActions: func([]tools.Action, string, string) error { return nil },
					AwaitApproval: func(context.Context, provider.ToolCall, *tools.Danger) error { return nil },
					Claim:         func() (func(), error) { return func() {}, nil },
					Run:           func(context.Context, provider.ToolCall) (string, error) { return "", nil },
				})
				p := Policy{ApprovalPolicy: "ask", AllowWrite: tc.write == grant, AllowExec: tc.write != grant}
				_, err := g.Invoke(t.Context(), p, provider.ToolCall{Name: name, Arguments: []byte(`{}`)})
				if grant {
					s.check(t, "pre validate goal assess record:ask wait:generic claim run release post")
					if err != nil {
						t.Errorf("%s: %v", name, err)
					}
				} else {
					s.check(t, "pre validate goal claim release")
					if !errors.Is(err, tools.ErrPermission) {
						t.Errorf("wrong grant allowed %s: %v", name, err)
					}
				}
			}
		}
	}
}
