package extbind

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/ext/hooks"
	"github.com/bivlabs/biv/core/internal/ext/plugins"
	"github.com/bivlabs/biv/core/internal/ext/trust"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestHookAllowCannotOverrideUnattendedDestructiveRefusal(t *testing.T) {
	call := outside("delete")
	f := configuredFixture(t, func(f *fixture, b *Binder) {
		userConfig(f, b, map[hooks.Event][]hookGroup{
			hooks.PreToolUse: command(call.Name, `printf '%s' '{"decision":"allow"}'`),
		})
	}, brief("change"), call)
	destructive := true
	f.add("delete", &mcp.ToolAnnotations{DestructiveHint: &destructive}, nil)
	q := loop()
	q.Unattended, q.ApprovalPolicy = true, "guarded"
	m := result(t, f.wait(f.submit(q).ID, ""), call.ID)
	if !m.IsError || !strings.Contains(m.Content, "needs_owner") || !strings.Contains(m.Content, "mcp_destructive") {
		t.Fatal(m)
	}
}

func TestHookOriginsAndUnattendedAsk(t *testing.T) {
	for _, tc := range []struct {
		name, decision  string
		ask, unattended bool
		refusal         string
	}{
		{"user", "allow", false, false, ""}, {"project", "allow", false, false, ""},
		{"unapproved project", "allow", true, false, ""}, {"plugin", "allow", true, false, ""},
		{"unattended", "ask", false, true, "needs_owner"}, {"user deny", "deny", false, false, "policy reason"},
		{"invalid rewrite", "allow", false, false, "invalid tool arguments"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			write := provider.ToolCall{ID: "write", Name: "write_file", Arguments: json.RawMessage(`{"path":"original","content":"text"}`)}
			proposed := `{"file_path":"changed","content":"new"}`
			if tc.name == "invalid rewrite" {
				write.Arguments = json.RawMessage(`{"path":"original","content":"text","native_fixture":true}`)
				proposed = `{"path":42,"content":"new"}`
			}
			script := fmt.Sprintf(`/bin/cat >> fired; printf '%%s' '{"decision":%q,"reason":"policy reason","updatedInput":%s}'`, tc.decision, proposed)
			cfg := map[hooks.Event][]hookGroup{hooks.PreToolUse: command("Write", script), hooks.PostToolUse: command("Write", `/bin/cat >> fired`)}
			f := configuredFixture(t, func(f *fixture, b *Binder) {
				writeFixture(t, filepath.Join(f.workspace, "initial"), "fixture")
				f.config.ExtHooks = b
				var calls atomic.Int32
				f.config.Backends[provider.OpenAI] = hookBackend{complete: func(context.Context, provider.Input) (provider.Turn, error) {
					if calls.Add(1) == 1 {
						return provider.Turn{ToolCalls: []provider.ToolCall{brief("change"), write}}, nil
					}
					return provider.Turn{Text: "done"}, nil
				}}
				var src HookSources
				switch tc.name {
				case "project", "unapproved project":
					src.ProjectHooks = configBytes(t, cfg)
					var err error
					src.ProjectFingerprint, err = trust.ProjectFingerprint(f.workspace, src.ProjectHooks, nil)
					if err != nil {
						t.Fatal(err)
					}
					if tc.name == "project" {
						if err := b.trust.Decide(f.ctx, trust.Subject{Kind: trust.KindProject, Origin: trust.OriginProject, ID: f.workspace}, "", src.ProjectFingerprint, trust.Allowed); err != nil {
							t.Fatal(err)
						}
					}
				case "plugin":
					dir := t.TempDir()
					writeFixture(t, filepath.Join(dir, "plugin.json"), `{"$schema":"https://agent-plugins.org/schemas/1.0.0/plugin.schema.json","name":"sample","extensions":{"fyi.biv":{"hooks":"hooks.json"}}}`)
					writeFixture(t, filepath.Join(dir, "hooks.json"), string(configBytes(t, cfg)))
					p, err := plugins.Install(f.ctx, f.config.Directory, dir)
					if err != nil {
						t.Fatal(err)
					}
					subject := trust.Subject{Kind: trust.KindPlugin, Origin: trust.OriginUser, ID: p.Name}
					if err := b.trust.Decide(f.ctx, subject, "", p.Digest, trust.Allowed); err != nil {
						t.Fatal(err)
					}
					src.Plugins = []HookPlugin{{Name: p.Name, Digest: p.Digest, Subject: subject}}
				default:
					userConfig(f, b, cfg)
				}
				b.options.HookSources = func(context.Context, string) (HookSources, error) { return src, nil }
			})
			q := loop()
			q.Unattended, q.AllowWrite, q.ApprovalPolicy = tc.unattended, true, "ask"
			if tc.unattended {
				q.ApprovalPolicy = "guarded"
			}
			r := f.submit(q)
			if tc.name == "unapproved project" {
				answerTrust(t, f, r, "decline")
			}
			if tc.ask {
				ev := f.wait(r.ID, "approval_requested")[0]
				if string(ev.Approval.ToolCall.Arguments) != string(write.Arguments) {
					t.Fatal(ev.Approval.ToolCall)
				}
				decide(t, f, r, ev)
			}
			evs := f.wait(r.ID, "")
			m := result(t, evs, "write")
			if tc.refusal != "" {
				if !m.IsError || !strings.Contains(m.Content, tc.refusal) {
					t.Fatalf("expected %s: %+v", tc.refusal, m)
				}
				if tc.unattended && !strings.Contains(m.Content, "policy reason") {
					t.Fatal(m)
				}
			} else {
				name, want := "changed", "new"
				if tc.ask {
					name, want = "original", "text"
				}
				got, err := os.ReadFile(filepath.Join(f.workspace, name))
				if err != nil || m.IsError || string(got) != want {
					t.Fatalf("target %s: %q, %v; tool %+v", name, got, err, m)
				}
			}
			seen := fired(t, f.workspace)
			if tc.name == "unapproved project" && len(seen) != 0 ||
				tc.refusal != "" && (len(seen) != 1 || seen[0].Event != hooks.PreToolUse) {
				t.Fatal(seen)
			}
			if got := slices.ContainsFunc(evs, func(e core.Event) bool { return e.Approval != nil }); got != tc.ask {
				t.Fatalf("approval %t, want %t", got, tc.ask)
			}
		})
	}
}

func TestHookChildInheritsRootSnapshotAndTaskMessagesAreNotPrompts(t *testing.T) {
	rootStarted, release := make(chan struct{}), make(chan struct{})
	var roots, children, resolved atomic.Int32
	read := provider.ToolCall{ID: "child-read", Name: "read_file", Arguments: json.RawMessage(`{"path":"anything"}`)}
	f := configuredFixture(t, func(f *fixture, b *Binder) {
		userConfig(f, b, map[hooks.Event][]hookGroup{
			hooks.PreToolUse:       command("Read", `/bin/cat >> fired; printf 'root denied this' >&2; exit 2`),
			hooks.UserPromptSubmit: command("", `/bin/cat >> fired`),
		})
		b.options.HookSources = func(context.Context, string) (HookSources, error) { resolved.Add(1); return HookSources{}, nil }
		f.config.Backends[provider.OpenAI] = hookBackend{complete: func(ctx context.Context, in provider.Input) (provider.Turn, error) {
			if in.Messages[0].Content == "worker" {
				if children.Add(1) == 1 {
					select {
					case <-release:
					case <-ctx.Done():
						return provider.Turn{}, ctx.Err()
					}
					return provider.Turn{ToolCalls: []provider.ToolCall{read}}, nil
				}
				return provider.Turn{Text: "worker done"}, nil
			}
			if roots.Add(1) == 1 {
				close(rootStarted)
				select {
				case <-release:
				case <-ctx.Done():
					return provider.Turn{}, ctx.Err()
				}
			}
			return provider.Turn{Text: "root done"}, nil
		}}
	})
	q := loop()
	q.MaxTasks, q.TaskTurns = 1, 2
	q.MaxTurns = 5
	root := f.submit(q)
	select {
	case <-rootStarted:
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}
	writeFixture(t, filepath.Join(f.config.Directory, "ext", "hooks.json"), `{"hooks":{}}`)
	child, err := f.engine.Delegate(f.ctx, root.ID, core.TaskRequest{RequestID: "worker", Prompt: "worker", MaxTurns: 2, MaxTokens: 64, Timeout: 10})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.engine.MessageTask(f.ctx, child.ID, core.TaskMessageRequest{RequestID: "status", To: root.ID, Text: "agent progress"}); err != nil {
		t.Fatal(err)
	}
	close(release)
	if m := result(t, f.wait(child.ID, ""), read.ID); !m.IsError || !strings.Contains(m.Content, "root denied this") {
		t.Fatal(m)
	}
	f.wait(root.ID, "")
	seen := fired(t, f.workspace)
	if resolved.Load() != 1 || len(seen) != 2 || seen[0].Event != hooks.UserPromptSubmit || seen[1].Event != hooks.PreToolUse || seen[1].SessionID != string(child.SessionID) {
		t.Fatalf("resolutions %d; hooks %+v", resolved.Load(), seen)
	}
}
