package plugins

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/ext/hooks"
	"github.com/bivlabs/biv/core/internal/ext/trust"
)

func TestNestedManifestInstall(t *testing.T) {
	for _, tc := range []struct {
		fixture, skills, transport string
		commands                   []string
	}{
		{"defaults", "skills", "stdio", []string{"echo start", "echo stop"}},
		{"paths", "library", "http", []string{"echo finish"}},
	} {
		t.Run(tc.fixture, func(t *testing.T) {
			src := t.TempDir()
			if err := os.CopyFS(src, os.DirFS(filepath.Join("testdata", tc.fixture))); err != nil {
				t.Fatal(err)
			}
			digest, err := trust.PluginFingerprint(src)
			if err != nil {
				t.Fatal(err)
			}
			v, err := Install(t.Context(), t.TempDir(), src)
			if err != nil {
				t.Fatal(err)
			}
			if v.Name != "calendar" || v.Version != "1.2" || v.Description != "Calendar tools" ||
				v.Digest != digest || !v.NeedsTrustQuestion() ||
				v.SkillRoot != filepath.Join(v.Dir, tc.skills) || !slices.Equal(v.Skills, []string{"dates"}) {
				t.Fatalf("installed manifest: %+v", v)
			}
			if len(v.Servers) != 1 {
				t.Fatalf("servers: %+v", v.Servers)
			}
			s := v.Servers[0]
			if s.Name != "dates" || s.Origin != "plugin" || s.Transport != tc.transport || s.Cwd != v.Dir ||
				tc.transport == "stdio" && (s.Command != "/bin/date" || !slices.Equal(s.Args, []string{"-u"})) ||
				tc.transport == "http" && s.URL != "https://example.invalid/calendar" {
				t.Fatalf("server: %+v", s)
			}
			var commands []string
			for _, h := range v.Hooks {
				if h.Origin != hooks.Plugin {
					t.Fatalf("unexpected hook origin: %s", h.Origin)
				}
				commands = append(commands, h.Command)
			}
			if !slices.Equal(commands, tc.commands) {
				t.Fatalf("hook commands: %q", commands)
			}
		})
	}
}

func TestNestedManifestRefusals(t *testing.T) {
	for _, tc := range []struct{ path, fields, reason string }{
		{".claude-plugin", `"name":"../escape"`, "safe plugin name"},
		{".codex-plugin", `"name":"sample","entry":"bun run activate"`, "JavaScript"},
		{".claude-plugin", `"name":"sample","hooks":["./start.ts"]`, "JavaScript"},
		{".codex-plugin", `"name":"sample","skills":"../outside"`, "inside"},
		{".claude-plugin", `"name":"sample","mcpServers":"./absent.json"`, "absent.json"},
		{".codex-plugin", `"name":"sample","hooks":{"Stop":[{"hooks":[{"type":"prompt"}]}]}`, "command hook"},
	} {
		src := t.TempDir()
		put(t, src, tc.path+"/plugin.json", "{"+tc.fields+"}")
		if _, err := Install(t.Context(), t.TempDir(), src); err == nil || !strings.Contains(err.Error(), tc.reason) {
			t.Errorf("%s: want %q refusal, got %v", tc.fields, tc.reason, err)
		}
	}
}

func TestRootManifestIsAuthoritative(t *testing.T) {
	src := fixture(t)
	put(t, src, ".claude-plugin/plugin.json", `{"name":"other"}`)
	put(t, src, "hooks/hooks.json", `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"echo stop"}]}]}}`)
	v, err := Read(src)
	if err != nil || v.Name != "sample" || v.NeedsTrustQuestion() {
		t.Fatalf("unexpected fallback components: %+v, %v", v, err)
	}
	put(t, src, "plugin.json", `{"name":"sample","entry":"index.ts"}`)
	if _, err := Read(src); !errors.Is(err, errJS) {
		t.Fatalf("fallback bypassed root manifest refusal: %v", err)
	}
}
