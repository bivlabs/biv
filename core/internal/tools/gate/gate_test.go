package gate

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
)

type trace []string

func (s *trace) add(step string) { *s = append(*s, step) }
func (s trace) check(t *testing.T, want string) {
	t.Helper()
	if !slices.Equal(s, strings.Fields(want)) {
		t.Errorf("trace = %v; want %s", s, want)
	}
}

func (s *trace) wrap(t *testing.T, p Ports) Gate {
	b := workspaceBinding(t, tools.Executor{Policy: tools.Policy{Write: true, Exec: true}, Processes: new(processes.Manager)})
	p.WorkspaceGrant = b.WorkspaceGrant
	g := Gate{Ports: p}
	g.Ports.Validate = func(c provider.ToolCall) error { s.add("validate"); return b.Validate(c) }
	g.Pre = func(args json.RawMessage) json.RawMessage { s.add("pre"); return args }
	g.Post = func(_ provider.ToolCall, out string, err error) {
		s.add("post")
	}
	g.Ports.CheckGoal = func() error { s.add("goal"); return p.CheckGoal() }
	g.Ports.Assess = func(ctx context.Context, c provider.ToolCall) tools.Assessment {
		s.add("assess")
		return p.Assess(ctx, c)
	}
	g.Ports.RecordActions = func(actions []tools.Action, id, handling string) error {
		s.add("record:" + handling)
		return p.RecordActions(actions, id, handling)
	}
	g.Ports.AwaitApproval = func(ctx context.Context, c provider.ToolCall, d *tools.Danger) error {
		reason := "generic"
		if d != nil {
			reason = d.Class
		}
		s.add("wait:" + reason)
		return p.AwaitApproval(ctx, c, d)
	}
	g.Ports.Claim = func() (func(), error) {
		s.add("claim")
		release, err := p.Claim()
		if err != nil {
			return nil, err
		}
		return func() { release(); s.add("release") }, nil
	}
	g.Ports.Run = func(ctx context.Context, c provider.ToolCall) (string, error) {
		s.add("run")
		return p.Run(ctx, c)
	}
	return g
}

func TestInvoke(t *testing.T) {
	guarded := Policy{ApprovalPolicy: "guarded", AllowWrite: true}
	ask := Policy{ApprovalPolicy: "ask", AllowWrite: true}
	failure := errors.New("fixture failure")
	action := tools.Action{Class: "shell_startup", Summary: "Change startup"}
	const refusal = `{"refused":"needs_owner","class":"shell_startup","summary":"Change startup","targets":[]}`
	const approved = "pre validate goal assess record:ask wait:shell_startup assess rules claim run release post"
	for _, tc := range []struct {
		name, tool string
		policy     Policy
		trace, out string
		err        error
	}{
		{"success", "write_file", guarded, approved, "result", nil},
		{"partial", "write_file", guarded, approved, "partial result", failure},
		{"denial", "write_file", guarded, "pre validate goal assess record:ask wait:shell_startup", "", tools.ErrPermission},
		{"goal failure", "write_file", guarded, "pre validate goal", "", failure},
		{"journal failure", "write_file", guarded, "pre validate goal assess record:ask", "", failure},
		{"rules veto", "write_file", guarded, "pre validate goal assess record:ask wait:shell_startup assess rules", "", failure},
		{"claim failure", "write_file", guarded, "pre validate goal assess record:ask wait:shell_startup assess rules claim", "", failure},
		{"ask", "write_file", ask, "pre validate goal assess record:ask wait:generic rules claim run release post", "result", nil},
		{"no grant", "write_file", Policy{ApprovalPolicy: "ask"}, "pre validate goal claim release", "", tools.ErrPermission},
		{"no grant conflict", "write_file", Policy{}, "pre validate goal claim", "", failure},
		{"unattended", "write_file", Policy{ApprovalPolicy: "guarded", AllowWrite: true, Unattended: true}, "pre validate goal assess record:refuse", refusal, tools.ErrPermission},
		{"agent client", "write_file", Policy{ApprovalPolicy: "guarded", AllowWrite: true, AgentClient: true}, "pre validate goal assess record:refuse", refusal, tools.ErrPermission},
		{"empty", "write_file", Policy{AllowWrite: true}, "pre validate goal assess record:run rules claim run release post", "result", nil},
		{"granted", "write_file", Policy{ApprovalPolicy: "granted", AllowWrite: true}, "pre validate goal assess record:run rules claim run release post", "result", nil},
		{"unavailable", "absent_tool", guarded, "pre validate assess record:run rules run post", "", tools.ErrArguments},
		{"ask read", "read_file", ask, "pre validate assess record:run rules run post", "result", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var s trace
			var ex tools.Executor
			actions := []tools.Action{action}
			if tc.name == "unavailable" {
				actions = nil
			}
			g := s.wrap(t, Ports{
				CheckGoal: func() error {
					if tc.name == "goal failure" {
						return failure
					}
					return nil
				},
				Assess: func(context.Context, provider.ToolCall) tools.Assessment { return tools.Assessment{Actions: actions} },
				RecordActions: func(a []tools.Action, id, handling string) error {
					if id != "id" || len(a) != len(actions) || len(a) != 0 && a[0].Class != action.Class {
						t.Fatalf("wrong classified call: %s %v", id, a)
					}
					if tc.name == "journal failure" {
						return failure
					}
					return nil
				},
				AwaitApproval: func(context.Context, provider.ToolCall, *tools.Danger) error {
					if tc.name == "denial" {
						return tools.ErrPermission
					}
					return nil
				},
				CheckRules: func(context.Context, provider.ToolCall, registry.Grant) error {
					s.add("rules")
					if tc.name == "rules veto" {
						return failure
					}
					return nil
				},
				Claim: func() (func(), error) {
					if tc.name == "claim failure" || tc.name == "no grant conflict" {
						return nil, failure
					}
					return func() {}, nil
				},
				Run: func(ctx context.Context, c provider.ToolCall) (string, error) {
					switch tc.name {
					case "partial":
						return "partial result", failure
					case "unavailable":
						return workspaceBinding(t, ex).Execute(ctx, c)
					}
					return "result", nil
				},
			})
			g.Post = func(c provider.ToolCall, out string, err error) {
				s.add("post")
				if c.ID != "id" || out != tc.out || !errors.Is(err, tc.err) {
					t.Errorf("post got %s %q %v", c.ID, out, err)
				}
			}
			out, err := g.Invoke(t.Context(), tc.policy, provider.ToolCall{ID: "id", Name: tc.tool, Arguments: []byte(`{}`)})
			s.check(t, tc.trace)
			if out.Output != tc.out || !errors.Is(err, tc.err) {
				t.Errorf("returned %q %v, want %q %v", out.Output, err, tc.out, tc.err)
			}
		})
	}
}

func TestCancelWhileWaiting(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	requested, done := make(chan struct{}), make(chan error, 1)
	var s trace
	g := s.wrap(t, Ports{
		CheckGoal:     func() error { return nil },
		Assess:        func(context.Context, provider.ToolCall) tools.Assessment { return tools.Assessment{} },
		RecordActions: func([]tools.Action, string, string) error { return nil },
		AwaitApproval: func(ctx context.Context, _ provider.ToolCall, _ *tools.Danger) error {
			close(requested)
			<-ctx.Done()
			return ctx.Err()
		},
	})
	go func() {
		_, err := g.Invoke(ctx, Policy{ApprovalPolicy: "ask", AllowWrite: true}, provider.ToolCall{Name: "edit_file", Arguments: []byte(`{}`)})
		done <- err
	}()
	select {
	case <-requested:
		cancel()
	case err := <-done:
		t.Fatalf("returned before requesting approval: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	s.check(t, "pre validate goal assess record:ask wait:generic")
}

func workspaceBinding(t *testing.T, e tools.Executor) *registry.Bound[tools.Assessment] {
	t.Helper()
	bound, err := tools.BindWorkspace(e)
	if err != nil {
		t.Fatal(err)
	}
	return bound
}
