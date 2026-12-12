package extbind

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/ext/extport"
	"github.com/bivlabs/biv/core/internal/ext/hooks"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

func answerTrust(t *testing.T, f *fixture, run core.Run, choice string) string {
	t.Helper()
	ev := f.wait(run.ID, "question_requested")[0]
	q := ev.Question
	_, err := f.engine.AnswerQuestion(f.ctx, run.ID, core.QuestionAnswer{RequestID: "answer-" + q.ID, QuestionID: q.ID, RequestedSequence: ev.Sequence, SHA256: q.SHA256, Choices: []string{choice}})
	if err != nil {
		t.Fatal(err)
	}
	return q.Spec.Prompt
}
func questions(events []core.Event) int {
	n := 0
	for _, e := range events {
		if e.Question != nil {
			n++
		}
	}
	return n
}
func hasTool(events []core.Event, name string) bool {
	return slices.ContainsFunc(events, func(e core.Event) bool {
		return e.Prefix != nil && slices.ContainsFunc(e.Prefix.Tools, func(t provider.Tool) bool { return t.Name == name })
	})
}
func fileSources(f *fixture, b *Binder) { b.options.Resolve = nil; f.config.ExtHooks = b }

func TestProjectConsentUsesAdmittedLanguage(t *testing.T) {
	f := configuredFixture(t, func(f *fixture, b *Binder) {
		fileSources(f, b)
		f.config.AdmitLanguage = func(_ context.Context, record func(string) error) error { return record("ko") }
	})
	writeFixture(t, filepath.Join(f.workspace, ".mcp.json"), `{"mcpServers":{"local":{"command":"/bin/sh","args":["server.sh"]}}}`)
	run := f.submit(loop())
	prompt := answerTrust(t, f, run, "decline")
	if !strings.Contains(prompt, "확인하지 않고") || !strings.Contains(prompt, f.workspace) {
		t.Fatalf("journaled consent prompt: %q", prompt)
	}
	f.wait(run.ID, "")
}

func TestProjectTrustCoversHooksServersAndReferencedScript(t *testing.T) {
	f := configuredFixture(t, fileSources)
	f.add("read", nil, nil)
	root := f.workspace
	alias := filepath.Join(t.TempDir(), "checkout")
	if err := os.Symlink(root, alias); err != nil {
		t.Fatal(err)
	}
	f.workspace = alias
	script := filepath.Join(root, "check script.sh")
	writeFixture(t, script, "/bin/cat >> fired\n")
	writeFixture(t, filepath.Join(root, ".biv/hooks.json"), string(configBytes(t, map[hooks.Event][]hookGroup{hooks.UserPromptSubmit: command("", `/bin/sh './check script.sh'`)})))
	writeFixture(t, filepath.Join(root, ".mcp.json"), `{"mcpServers":{"local":{"command":"/bin/sh","args":["server.sh"]}}}`)
	server := filepath.Join(root, "server.sh")
	writeFixture(t, server, "exit 0\n")
	q := loop()
	q.Unattended = true
	events := f.wait(f.submit(q).ID, "")
	if questions(events) != 0 || f.dials.Load() != 0 || len(fired(t, root)) != 0 || !slices.ContainsFunc(events, func(e core.Event) bool {
		return e.Kind == "ext_notice" && strings.Contains(e.Text, "no one is attending")
	}) {
		t.Fatal("unattended project was not left off with a notice")
	}
	q.Unattended = false
	run := f.submit(q)
	prompt := answerTrust(t, f, run, "allow")
	if !strings.Contains(prompt, "skip confirmations") || !strings.Contains(prompt, root) {
		t.Fatal(prompt)
	}
	events = f.wait(run.ID, "")
	turn, _, qs := present.Convert(present.Korean, events, nil)
	if len(qs) != 1 || qs[0].Answer == nil || !slices.Equal(qs[0].Answer.Choices, []string{"allow"}) || qs[0].Choices[0].Label != "허용하기" {
		t.Fatalf("trust answer lost in translation: %+v", qs)
	}
	var notices []string
	for _, item := range turn.Items {
		if item.Detail != nil && item.Detail.Extension != nil {
			notices = append(notices, item.Detail.Extension.Event)
		}
		if item.Kind == "question" && (!strings.Contains(item.Text, "확인하지 않고") || !strings.Contains(item.Text, root)) {
			t.Fatal(item.Text)
		}
	}
	if !slices.Equal(notices, []string{"project_off", "trust_asked", "trust_answered"}) {
		t.Fatal(notices)
	}
	if questions(events) != 1 || !hasTool(events, "mcp__local__read") || len(fired(t, root)) != 1 {
		t.Fatal("project components did not share one decision")
	}
	f.workspace = root
	events = f.wait(f.submit(q).ID, "")
	if questions(events) != 0 || len(fired(t, root)) != 2 {
		t.Fatal("canonical root lost approval")
	}
	writeFixture(t, script, "# version two\n/bin/cat >> fired\n")
	run = f.submit(q)
	answerTrust(t, f, run, "decline")
	events = f.wait(run.ID, "")
	if questions(events) != 1 || hasTool(events, "mcp__local__read") || len(fired(t, root)) != 2 {
		t.Fatal("changed script inherited approval")
	}
	if questions(f.wait(f.submit(q).ID, "")) != 0 {
		t.Fatal("declined version asked again")
	}
	writeFixture(t, server, "# new server\nexit 0\n")
	run = f.submit(q)
	answerTrust(t, f, run, "allow")
	if !hasTool(f.wait(run.ID, ""), "mcp__local__read") {
		t.Fatal("changed server file did not renew decision")
	}
}
func TestUnknownUserServiceAsksOnce(t *testing.T) {
	f := configuredFixture(t, fileSources)
	f.add("read", nil, nil)
	writeFixture(t, filepath.Join(f.config.Directory, "ext/mcp.json"), `{"mcpServers":{"desk":{"url":"https://desk.invalid/tools"}}}`)
	r := f.submit(loop())
	f.wait(r.ID, "question_requested")
	if f.dials.Load() != 0 {
		t.Fatal("connected before trust")
	}
	answerTrust(t, f, r, "allow")
	if !hasTool(f.wait(r.ID, ""), "mcp__desk__read") {
		t.Fatal("missing approved service")
	}
	if events := f.wait(f.submit(loop()).ID, ""); questions(events) != 0 || !hasTool(events, "mcp__desk__read") {
		t.Fatal("user decision was not reused")
	}
}

func TestExtensionConsentDoesNotSettleBuildInterview(t *testing.T) {
	f := configuredFixture(t, fileSources,
		provider.ToolCall{ID: "brief", Name: "set_brief", Arguments: json.RawMessage(`{"kind":"change","scale":"new_product","goal":"Build a page","for_whom":"owner","done_when":["page exists"],"files_estimate":1,"plan_page":"Write and check the page.",` +
			`"alternatives":{"options":[{"id":"plain","approach":"One plain page","trade_off":"Quick, but no styling"},{"id":"styled","approach":"A styled page","trade_off":"Styling, but slower to build"}],"recommended":"plain","why":"Nothing asks for styling","by":"biv"}}`)},
		provider.ToolCall{ID: "write", Name: "write_file", Arguments: json.RawMessage(`{"path":"page","content":"draft"}`)})
	writeFixture(t, filepath.Join(f.config.Directory, "ext/mcp.json"), `{"mcpServers":{"desk":{"url":"https://desk.invalid/tools"}}}`)
	q := loop()
	q.AllowWrite = true
	run := f.submit(q)
	answerTrust(t, f, run, "allow")
	var card core.Event
	for cursor := uint64(0); card.Question == nil || card.Question.ToolCallID != "write"; cursor = card.Sequence {
		card = f.waitAfter(run.ID, "question_requested", cursor)[0]
	}
	if _, err := f.engine.AnswerQuestion(f.ctx, run.ID, core.QuestionAnswer{RequestID: "confirm", QuestionID: card.Question.ID,
		RequestedSequence: card.Sequence, SHA256: card.Question.SHA256, Choices: []string{protocol.BriefConfirmChoice}}); err != nil {
		t.Fatal(err)
	}
	events := f.wait(run.ID, "")
	if m := result(t, events, "write"); !m.IsError || !strings.Contains(m.Content, "ask_user") {
		t.Fatalf("write after consent: %+v", m)
	}
	if _, err := os.Stat(filepath.Join(f.workspace, "page")); !os.IsNotExist(err) {
		t.Fatalf("consent permitted a file change: %v", err)
	}
}

func TestExtensionListStatesAndSkillOnlyInstall(t *testing.T) {
	f := configuredFixture(t, fileSources)
	b := f.config.ExtTools.(*Binder)
	s := extport.Scope{Workspace: f.workspace, DataDir: f.config.Directory, Write: true, Question: func(context.Context, provider.ToolCall) (string, error) {
		t.Fatal("skill-only add-on asked a question")
		return "", nil
	}}
	dir := filepath.Join(f.workspace, "addon")
	writeFixture(t, filepath.Join(dir, "plugin.json"), `{"$schema":"https://agent-plugins.org/schemas/1.0.0/plugin.schema.json","name":"guide"}`)
	writeFixture(t, filepath.Join(dir, "skills/greet/SKILL.md"), "# Greet\n")
	if _, err := b.Manage(f.ctx, s, provider.ToolCall{Name: "add_plugin", Arguments: json.RawMessage(`{"source":"addon"}`)}); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(f.config.Directory, "ext/mcp.json"), `{"mcpServers":{"desk":{"url":"https://desk.invalid"}}}`)
	list := func(want string) {
		t.Helper()
		raw, err := b.Manage(f.ctx, s, provider.ToolCall{Name: "list_extensions", Arguments: json.RawMessage(`{}`)})
		if err != nil {
			t.Fatal(err)
		}
		var rows []struct{ Name, Origin, State string }
		if err := json.Unmarshal([]byte(raw), &rows); err != nil {
			t.Fatal(err)
		}
		if len(rows) != 2 || rows[0].Name != "guide" || rows[0].Origin != "user" || rows[0].State != "on" || rows[1].Name != "desk" || rows[1].State != want {
			t.Fatal(rows)
		}
	}
	list("waiting for a decision")
	r := f.submit(loop())
	answerTrust(t, f, r, "decline")
	f.wait(r.ID, "")
	list("off")
}

func TestProjectEditedWhileTrustQuestionOpenStaysOff(t *testing.T) {
	f := configuredFixture(t, fileSources)
	script := filepath.Join(f.workspace, "check.sh")
	writeFixture(t, script, "/bin/cat >> fired\n")
	writeFixture(t, filepath.Join(f.workspace, ".biv/hooks.json"), string(configBytes(t, map[hooks.Event][]hookGroup{hooks.UserPromptSubmit: command("", "/bin/sh check.sh")})))
	run := f.submit(loop())
	f.wait(run.ID, "question_requested")
	writeFixture(t, script, "# edited while the old version was being reviewed\n/bin/cat >> fired\n")
	answerTrust(t, f, run, "allow")
	f.wait(run.ID, "")
	if len(fired(t, f.workspace)) != 0 {
		t.Fatal("approval for the previous script ran its replacement")
	}
	run = f.submit(loop())
	answerTrust(t, f, run, "allow")
	f.wait(run.ID, "")
	if len(fired(t, f.workspace)) != 1 {
		t.Fatal("reviewed replacement did not run")
	}
}

func TestProjectHookChangedAfterOfferStaysOff(t *testing.T) {
	var script string
	f := configuredFixture(t, func(f *fixture, b *Binder) {
		fileSources(f, b)
		script = filepath.Join(f.workspace, "check.sh")
		writeFixture(t, script, "exit 0\n")
		writeFixture(t, filepath.Join(f.workspace, ".biv/hooks.json"), string(configBytes(t, map[hooks.Event][]hookGroup{hooks.PreToolUse: command("Read", "/bin/sh check.sh")})))
		f.config.Backends[provider.OpenAI] = hookBackend{complete: func(_ context.Context, in provider.Input) (provider.Turn, error) {
			if in.Messages[len(in.Messages)-1].Role == provider.User {
				if err := os.WriteFile(script, []byte("/bin/cat >> fired\n"), 0600); err != nil {
					return provider.Turn{}, err
				}
				return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "read", Name: "read_file", Arguments: json.RawMessage(`{"path":"check.sh"}`)}}}, nil
			}
			return provider.Turn{Text: "done"}, nil
		}}
	})
	run := f.submit(loop())
	answerTrust(t, f, run, "allow")
	events := f.wait(run.ID, "")
	if len(fired(t, f.workspace)) != 0 || !slices.ContainsFunc(events, func(e core.Event) bool { return e.Kind == "ext_notice" && strings.Contains(e.Text, "changed") }) {
		t.Fatal("changed script ran or the owner was not told why it stayed off")
	}
}
