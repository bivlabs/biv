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
	"github.com/bivlabs/biv/core/internal/ext/trust"
	"github.com/bivlabs/biv/core/internal/provider"
)

type hookGroup struct {
	Matcher string        `json:"matcher,omitempty"`
	Hooks   []hookCommand `json:"hooks"`
}

type hookCommand struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout,omitempty"`
}

func command(matcher, script string) []hookGroup {
	return []hookGroup{{matcher, []hookCommand{{Type: "command", Command: script}}}}
}

func writeFixture(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func configBytes(t *testing.T, groups map[hooks.Event][]hookGroup) []byte {
	t.Helper()
	data, err := json.Marshal(map[string]any{"hooks": groups})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func userConfig(f *fixture, b *Binder, groups map[hooks.Event][]hookGroup) {
	f.t.Helper()
	path := filepath.Join(f.config.Directory, "ext", "hooks.json")
	data := configBytes(f.t, groups)
	writeFixture(f.t, path, string(data))
	digest, err := trust.DefinitionFingerprint(data)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := b.trust.Decide(f.ctx, trust.Subject{Kind: trust.KindHook, Origin: trust.OriginUser, ID: path}, "", digest, trust.Allowed); err != nil {
		f.t.Fatal(err)
	}
	f.config.ExtHooks = b
}

func fired(t *testing.T, dir string) []hooks.Input {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "fired"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var all []hooks.Input
	for line := range strings.Lines(string(data)) {
		var in hooks.Input
		if err := json.Unmarshal([]byte(line), &in); err != nil {
			t.Fatal(err)
		}
		all = append(all, in)
	}
	return all
}

func decide(t *testing.T, f *fixture, r core.Run, ev core.Event) {
	t.Helper()
	_, err := f.engine.DecideApproval(f.ctx, r.ID, core.ApprovalDecision{RequestID: "approved", ApprovalID: ev.Approval.ID, RequestedSequence: ev.Sequence, SHA256: ev.Approval.SHA256, Decision: "approve"})
	if err != nil {
		t.Fatal(err)
	}
}

func TestHookToolLifecycleAndSteerReplay(t *testing.T) {
	const capture = `/bin/cat >> fired; `
	const rewrite = `printf '%s\n' '{"updatedInput":{"file_path":"actual"}}'`
	read := provider.ToolCall{ID: "read", Name: "read_file", Arguments: json.RawMessage(`{"path":"original"}`)}
	var inputs atomic.Int32
	f := configuredFixture(t, func(f *fixture, b *Binder) {
		userConfig(f, b, map[hooks.Event][]hookGroup{
			hooks.SessionStart:     command("", capture+`printf '%s' '{"additionalContext":"session note"}'`),
			hooks.UserPromptSubmit: command("", capture+`printf '%s' '{"additionalContext":"prompt note"}'`),
			hooks.PreToolUse:       command("Read", capture+rewrite),
			hooks.PostToolUse:      command("Read", capture+`printf '%s' '{"decision":"block","reason":"verify result","additionalContext":"post note"}'`),
			hooks.Stop:             command("", capture+`printf '%s' '{"continue":false,"decision":"block","reason":"ignored"}'`),
		})
		project := configBytes(t, map[hooks.Event][]hookGroup{hooks.PreToolUse: command("Read", `printf '%s' '{"decision":"ask","reason":"check the read"}'`)})
		digest, err := trust.ProjectFingerprint(f.workspace, project, nil)
		if err != nil {
			t.Fatal(err)
		}
		b.options.HookSources = func(context.Context, string) (HookSources, error) {
			return HookSources{ProjectHooks: project, ProjectFingerprint: digest}, nil
		}
		if err := b.trust.Decide(f.ctx, trust.Subject{Kind: trust.KindProject, Origin: trust.OriginProject, ID: f.workspace}, "", digest, trust.Allowed); err != nil {
			t.Fatal(err)
		}
		writeFixture(t, filepath.Join(f.workspace, "actual"), "actual-content")
		f.config.Backends[provider.OpenAI] = hookBackend{complete: func(_ context.Context, in provider.Input) (provider.Turn, error) {
			if inputs.Add(1) == 1 {
				return provider.Turn{ToolCalls: []provider.ToolCall{read}}, nil
			}
			return provider.Turn{Text: "done"}, nil
		}}
	})
	r := f.submit(loop())
	ev := f.wait(r.ID, "approval_requested")[0]
	if string(ev.Approval.ToolCall.Arguments) != `{"path":"actual"}` {
		t.Fatal(string(ev.Approval.ToolCall.Arguments))
	}
	for range 2 {
		if _, err := f.engine.Steer(f.ctx, r.ID, core.Instruction{RequestID: "steer", Text: "delivered once"}); err != nil {
			t.Fatal(err)
		}
	}
	decide(t, f, r, ev)
	events := f.wait(r.ID, "")
	m := result(t, events, "read")
	for _, text := range []string{"actual-content", "post note", "verify result"} {
		if !strings.Contains(m.Content, text) {
			t.Fatal(m)
		}
	}
	var got []hooks.Event
	for _, in := range fired(t, f.workspace) {
		got = append(got, in.Event)
		if in.SessionID != string(r.SessionID) || in.CWD != f.workspace {
			t.Fatal(in)
		}
		if in.Event == hooks.PreToolUse && (in.ToolName != "Read" || string(in.ToolInput) != `{"file_path":"original"}`) {
			t.Fatal(in)
		}
		if in.Event == hooks.PostToolUse && (!strings.Contains(string(in.ToolResult), "actual-content") || string(in.ToolInput) != `{"file_path":"actual"}`) {
			t.Fatal(in)
		}
	}
	if !slices.Equal(got, []hooks.Event{hooks.SessionStart, hooks.UserPromptSubmit, hooks.PreToolUse, hooks.PostToolUse, hooks.UserPromptSubmit, hooks.Stop}) {
		t.Fatal(got)
	}
	count := 0
	for _, ev := range events {
		if ev.Kind == "hook_context" {
			count++
		}
		if ev.Prefix != nil && strings.Contains(ev.Prefix.System, "session note") {
			t.Fatal("hook text changed system prefix")
		}
	}
	if count != 3 {
		t.Fatal(count)
	}
	q := loop()
	q.SessionID = r.SessionID
	f.wait(f.submit(q).ID, "")
	if n := len(fired(t, f.workspace)); n != len(got)+2 {
		t.Fatalf("continuation fired %d additional hooks", n-len(got))
	}
	f.wait(f.submit(core.Request{}).ID, "")
	if n := len(fired(t, f.workspace)); n != len(got)+2 {
		t.Fatal("legacy run fired a hook")
	}
}

type hookBackend struct {
	model
	complete func(context.Context, provider.Input) (provider.Turn, error)
}

func (b hookBackend) Complete(ctx context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
	return b.complete(ctx, in)
}

func TestHookFirstPromptBlockedWithoutModel(t *testing.T) {
	f := configuredFixture(t, func(f *fixture, b *Binder) {
		userConfig(f, b, map[hooks.Event][]hookGroup{hooks.UserPromptSubmit: command("", `printf 'do not submit' >&2; exit 2`)})
		f.config.Backends[provider.OpenAI] = hookBackend{complete: func(context.Context, provider.Input) (provider.Turn, error) {
			return provider.Turn{}, fmt.Errorf("blocked prompt reached model")
		}}
	})
	events := f.wait(f.submit(loop()).ID, "")
	if slices.ContainsFunc(events, func(ev core.Event) bool {
		return ev.ModelRequest != nil || ev.Message != nil && ev.Message.Role == provider.User
	}) ||
		!slices.ContainsFunc(events, func(ev core.Event) bool {
			return ev.Message != nil && ev.Message.Role == provider.Assistant && ev.Message.Content == "do not submit"
		}) {
		t.Fatal("blocked prompt or wrong final answer")
	}
}

func TestHookFirstEligibleRunAndChangedUserConfig(t *testing.T) {
	f := configuredFixture(t, func(f *fixture, b *Binder) {
		userConfig(f, b, map[hooks.Event][]hookGroup{hooks.SessionStart: command("", `/bin/cat >> fired`)})
	})
	legacy := f.submit(core.Request{})
	f.wait(legacy.ID, "")
	q := loop()
	q.SessionID = legacy.SessionID
	f.wait(f.submit(q).ID, "")
	if seen := fired(t, f.workspace); len(seen) != 1 || seen[0].Event != hooks.SessionStart {
		t.Fatal(seen)
	}
	path := filepath.Join(f.config.Directory, "ext", "hooks.json")
	writeFixture(t, path, string(configBytes(t, map[hooks.Event][]hookGroup{hooks.UserPromptSubmit: command("", `/bin/cat >> fired`)})))
	q.Unattended = true
	evs := f.wait(f.submit(q).ID, "")
	if len(fired(t, f.workspace)) != 1 || !slices.ContainsFunc(evs, func(e core.Event) bool { return e.Kind == "ext_notice" && strings.Contains(e.Text, "unapproved") }) || slices.ContainsFunc(evs, func(e core.Event) bool { return e.Question != nil }) {
		t.Fatal("changed hook ran or waited for an unattended decision")
	}
}

func TestHookStopBound(t *testing.T) {
	for _, tc := range []struct{ turns, rounds int }{{1, 0}, {2, 1}, {5, 2}} {
		t.Run(fmt.Sprint(tc.turns), func(t *testing.T) {
			f := configuredFixture(t, func(f *fixture, b *Binder) {
				userConfig(f, b, map[hooks.Event][]hookGroup{hooks.Stop: command("", `/bin/cat >> fired; printf 'try once more' >&2; exit 2`)})
			})
			q := loop()
			q.MaxTurns = tc.turns
			events := f.wait(f.submit(q).ID, "")
			rounds, modelCalls := 0, 0
			for _, ev := range events {
				if ev.Kind == "hook_stop_round" && ev.Message != nil && ev.Message.Content == "try once more" {
					rounds++
				}
				if ev.ModelRequest != nil {
					modelCalls++
				}
			}
			seen := fired(t, f.workspace)
			if rounds != tc.rounds || modelCalls != 1+rounds || len(seen) != rounds {
				t.Fatalf("rounds %d calls %d hooks %d", rounds, modelCalls, len(seen))
			}
			for i, in := range seen {
				if in.LastAssistantMessage != "done" || in.StopHookActive != (i > 0) {
					t.Fatal(in)
				}
			}
		})
	}
}
