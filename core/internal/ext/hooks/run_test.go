//go:build unix

package hooks

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func script(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nset -e\n"+body+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
}

func TestHookUsesCallerEnvironment(t *testing.T) {
	dir, bin := t.TempDir(), t.TempDir()
	t.Setenv("BIV_TEST_PARENT_ONLY", "not-for-hooks")
	script(t, bin, "inspect-env", `printf '%s\n' "$PATH" "$HOME" "$USER" "$LANG" "$TMPDIR" "$SHELL" "$BIV" "$BIV_PROJECT_DIR" "${BIV_TEST_PARENT_ONLY-unset}" > seen`)
	base := []string{"PATH=" + bin, "HOME=" + dir, "USER=tester", "LANG=C", "TMPDIR=" + dir, "SHELL=/bin/sh", "BIV=wrong", "BIV_PROJECT_DIR=wrong"}
	h := Hook{Event: SessionStart, Origin: User, Command: "inspect-env", Timeout: 2 * time.Second}
	out, err := Run(t.Context(), []Hook{h}, Input{Event: SessionStart, CWD: dir}, base)
	if err != nil || len(out.Notices) != 0 {
		t.Fatal(out.Notices, err)
	}
	want := strings.Join([]string{bin, dir, "tester", "C", dir, "/bin/sh", "1", dir, "unset", ""}, "\n")
	if got, err := os.ReadFile(filepath.Join(dir, "seen")); err != nil || string(got) != want {
		t.Fatalf("hook environment: got %q, want %q (err=%v)", got, want, err)
	}
}

func TestParallelHooksMergeInConfigOrder(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, "ready"), 0600); err != nil {
		t.Fatal(err)
	}
	script(t, dir, "first", `cat > captured
read value < ready
echo '{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"ask","permissionDecisionReason":"first","additionalContext":"A","updatedInput":{"command":"echo first"}}}'`)
	script(t, dir, "second", `cat >/dev/null
echo ready > ready
echo '{"decision":"allow","reason":"second","additionalContext":"B","updatedInput":{"command":"echo second"}}'`)
	script(t, dir, "block", `cat >/dev/null
echo blocked >&2
exit 2`)
	script(t, dir, "broken", `cat >/dev/null
echo error-text >&2
exit 1`)
	const cfg = `{"hooks":{"PreToolUse":[{"matcher":"Read|Write","hooks":[{"type":"command","command":"touch wrong"}]},
	{"matcher":"Bash","hooks":[{"type":"command","command":"./first","timeout":2},{"type":"command","command":"./second","timeout":2}]},
	{"hooks":[{"type":"command","command":"./block"},{"type":"command","command":"./broken"}]}]}}`
	h, err := Parse([]byte(cfg), Project)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	in := Input{Event: PreToolUse, CWD: dir, SessionID: "s", ToolName: "run_command", ToolUseID: "call", ToolInput: json.RawMessage(`{"argv":["echo","input"],"observe":{"paths":["x"]}}`)}
	o, err := Run(ctx, h, in, []string{"PATH=/usr/bin:/bin"})
	if err != nil || o.Decision != Deny || o.Reason != "first\nsecond\nblocked" || o.AdditionalContext != "A\nB" ||
		!equalJSON(o.UpdatedInput, `{"argv":["echo","second"],"observe":{"paths":["x"]}}`) ||
		len(o.Notices) != 1 || !strings.Contains(o.Notices[0].Text, "status 1: error-text") {
		t.Fatalf("%+v %v", o, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "wrong")); !os.IsNotExist(err) {
		t.Fatal("nonmatching hook ran", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "captured"))
	var wire map[string]any
	if err != nil || json.Unmarshal(raw, &wire) != nil || wire["session_id"] != "s" || wire["cwd"] != dir || wire["hook_event_name"] != "PreToolUse" ||
		wire["tool_use_id"] != "call" || wire["tool_name"] != "Bash" {
		t.Fatal(string(raw), err)
	}
	input, ok := wire["tool_input"].(map[string]any)
	if !ok || len(input) != 1 || input["command"] != "echo input" {
		t.Fatal(string(raw))
	}
}

func TestOriginFiltersBeforeMerging(t *testing.T) {
	dir := t.TempDir()
	script(t, dir, "decision", `cat > input
printf '%s\n' "{\"hookSpecificOutput\":{\"permissionDecision\":\"$1\",\"updatedInput\":{\"file_path\":\"new\"}}}"`)
	in := Input{Event: PostToolUse, SessionID: "s", CWD: dir, ToolName: "read_file", ToolInput: json.RawMessage(`{"path":"old"}`), ToolResult: json.RawMessage(`"contents"`)}
	for _, tc := range []struct {
		origin         Origin
		decision, want Decision
		rewrite        bool
	}{
		{User, Allow, Allow, true}, {Project, Allow, Allow, true}, {Plugin, Allow, "", false}, {Plugin, Ask, Ask, false}, {Plugin, Deny, Deny, false},
	} {
		h, err := Parse([]byte(`{"hooks":{"PostToolUse":[{"matcher":"Read","hooks":[{"type":"command","command":"./decision `+string(tc.decision)+`"}]}]}}`), tc.origin)
		if err != nil {
			t.Fatal(err)
		}
		o, err := Run(t.Context(), h, in, []string{"PATH=/usr/bin:/bin"})
		if err != nil || o.Decision != tc.want || len(o.Notices) != 0 || (o.UpdatedInput != nil) != tc.rewrite ||
			tc.rewrite && !equalJSON(o.UpdatedInput, `{"path":"new"}`) {
			t.Fatal(tc, o, err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, "input"))
	var payload struct {
		Response string `json:"tool_response"`
	}
	if err != nil || json.Unmarshal(raw, &payload) != nil || payload.Response != "contents" {
		t.Fatal(string(raw), err)
	}
}

func TestDeadlineDiscardsPartialHookDecision(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, "hold"), 0600); err != nil {
		t.Fatal(err)
	}
	script(t, dir, "block", `cat >/dev/null
echo '{"decision":"deny"}'
read value < hold`)
	h, err := Parse([]byte(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"./block","timeout":1}]}]}}`), User)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	o, err := Run(ctx, h, Input{Event: Stop, CWD: dir}, []string{"PATH=/usr/bin:/bin"})
	if err != nil || o.Decision != "" || len(o.Notices) != 1 || !strings.Contains(o.Notices[0].Text, "deadline") || ctx.Err() != nil {
		t.Fatal(o, err)
	}
}

func TestStructuredStopAndPermissionResponses(t *testing.T) {
	o := parseOutput(Stop, 0, []byte(`{"decision":"block","reason":"retry","continue":false,"systemMessage":"owner notice","additionalContext":"evidence"}`), nil)
	if o.Decision != Deny || o.Reason != "retry" || o.Continue == nil || *o.Continue || o.SystemMessage != "owner notice" || o.AdditionalContext != "evidence" {
		t.Fatal(o)
	}
	o = parseOutput(PermissionRequest, 0, []byte(`{"hookSpecificOutput":{"decision":{"behavior":"deny","message":"blocked"}}}`), nil)
	if o.Decision != Deny || o.Reason != "blocked" {
		t.Fatal(o)
	}
	for _, bad := range []string{"not JSON", "null", `{"decision":"typo"}`, `{"hookSpecificOutput":{"hookEventName":"Stop","permissionDecision":"allow"}}`} {
		o = parseOutput(PreToolUse, 0, []byte(bad), nil)
		if o.Decision != "" || len(o.Notices) != 1 {
			t.Fatal(bad, o)
		}
	}
	o = Outcome{Decision: Allow}
	o.merge(Outcome{Decision: Ask})
	o.merge(Outcome{Decision: Allow})
	if o.Decision != Ask {
		t.Fatal(o)
	}
}

func TestRejectInvalidConfig(t *testing.T) {
	for _, cfg := range []string{
		`{"hooks":{"Before":[]}}`,
		`{"hooks":{"Stop":[{"matcher":"[","hooks":[]}]}}`,
		`{"hooks":{"Stop":[{"hooks":[{"type":"http","command":"x"}]}]}}`,
		`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"x","timeout":-1}]}]}}`,
		`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"x","origin":"user"}]}]}}`,
	} {
		if _, err := Parse([]byte(cfg), Plugin); err == nil {
			t.Fatal("accepted", cfg)
		}
	}
}
