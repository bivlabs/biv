package cli_test

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/cli"
)

func TestSetupConnectsTheTerminalsClaudeCodeWhereBivCoreFindsNone(t *testing.T) {
	h := newSetupHome(t)
	socket := filepath.Join(h.data, "core.sock")
	engine := serveSetupEngine(t, socket, "missing")
	here := putTerminalClaude(t)
	var out bytes.Buffer
	_, state := cli.SetupAccountQuestions(bounded(t), socket, "fixture-manage", "ko", strings.NewReader("n\ny\nn\n"), &out)
	_, posts, _ := engine.seen()
	if state != "missing" || strings.Contains(out.String(), "https://example.com/install") || !slices.Equal(posts, []string{
		`POST /v1/auth/claude-code {"enabled":true,"accept_terms":true}`,
		`POST /v1/auth/claude-code {"enabled":true,"accept_terms":true,"executable":"` + here + `"}`,
	}) {
		t.Fatalf("state %s, posts %v, said %q", state, posts, out.String())
	}
}

func TestSetupSaysHowToUpdateAClaudeCodeTooOldForTheSlots(t *testing.T) {
	old, plain := "2.1.352 (Claude Code)", `[{"name":"work","primary":{"provider":"anthropic","auth":"oauth","model":"claude-haiku-5-5"},"switch_at_percent":20,"stop_at_percent":3}]`
	for _, tc := range []struct {
		name, file, version, slots, update string
	}{
		{"homebrew stable", "Caskroom/claude-code/2.1.352/claude", old, "[]", "HOMEBREW_NO_AUTOREMOVE=1 brew uninstall claude-code && brew install claude-code@latest"},
		{"homebrew latest", "Caskroom/claude-code@latest/2.1.352/claude", old, "[]", "brew upgrade claude-code@latest"},
		{"the terminal's", "claude", old, "[]", "claude update"},
		{"not the terminal's", "other place/claude", old, "[]", "'PROGRAM' update"},
		{"new enough", "claude", "2.1.354 (Claude Code)", "[]", ""},
		{"models it can run", "claude", old, plain, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newSetupHome(t)
			engine := serveSetupEngine(t, filepath.Join(h.data, "core.sock"), "on")
			engine.offer(tc.slots, 0)
			file := filepath.Join(h.dir, tc.file)
			program := file
			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(tc.file, "Caskroom") {
				program = filepath.Join(h.dir, "claude")
				if err := os.Symlink(file, program); err != nil {
					t.Fatal(err)
				}
			}
			engine.program, engine.version = program, tc.version
			var out bytes.Buffer
			_ = cli.RunSetup(bounded(t), []string{"setup", "--data-dir", h.data, "--no-input", "--biv-core", h.bivCore},
				cli.Streams{In: strings.NewReader(""), Out: &out, Err: &out})
			steps, _ := cli.SetupSaid("en", out.String())
			said := "  · Claude Code 2.1.352 can't run Biv's Claude models, which need 2.1.354 or later\n    Update: " +
				strings.ReplaceAll(tc.update, "PROGRAM", program) + "\n"
			if slices.Contains(steps, "claude-code-old") != (tc.update != "") || tc.update != "" && !strings.Contains(out.String(), said) {
				t.Fatalf("want %q in:\n%s", said, out.String())
			}
		})
	}
}
