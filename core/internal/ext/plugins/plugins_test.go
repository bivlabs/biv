package plugins

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/ext/hooks"
	"github.com/bivlabs/biv/core/internal/ext/launch"
	"github.com/bivlabs/biv/core/internal/ext/trust"
)

const fixtureManifest = `{"$schema":"https://agent-plugins.org/schemas/1.0.0/plugin.schema.json","name":"sample"}`

func put(t *testing.T, root, path, body string) {
	t.Helper()
	path = filepath.Join(root, path)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func fixture(t *testing.T) string {
	t.Helper()
	src := t.TempDir()
	put(t, src, "plugin.json", fixtureManifest)
	put(t, src, "skills/one/SKILL.md", "instructions")
	return src
}

func TestInstalledVersionsAreCompleteAndIndependent(t *testing.T) {
	data, src := t.TempDir(), fixture(t)
	put(t, src, ".hidden", "first")
	first, err := Install(t.Context(), data, src)
	if err != nil {
		t.Fatal(err)
	}
	want, err := trust.PluginFingerprint(src)
	if err != nil || first.Digest != want || first.NeedsTrustQuestion() ||
		!slices.Equal(first.Skills, []string{"one"}) || first.SkillRoot != filepath.Join(first.Dir, "skills") {
		t.Fatalf("skills-only version: %+v; source fingerprint %s, %v", first, want, err)
	}
	again, err := Install(t.Context(), data, src)
	if err != nil || again.Dir != first.Dir {
		t.Fatalf("reinstall: %+v, %v", again, err)
	}
	put(t, src, ".hidden", "second")
	second, err := Install(t.Context(), data, src)
	if err != nil || second.Digest == first.Digest {
		t.Fatalf("new version: %+v, %v", second, err)
	}
	put(t, first.Dir, ".hidden", "tampered")
	if _, err := Load(data, first.Name, first.Digest); err == nil {
		t.Fatal("loaded modified package under its old digest")
	}
	if err := Uninstall(data, "../sample", second.Digest); err == nil {
		t.Fatal("accepted traversal in uninstall")
	}
	if err := Uninstall(data, first.Name, first.Digest); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(first.Dir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("uninstalled version remains: %v", err)
	}
	if _, err := Load(data, second.Name, second.Digest); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(filepath.Dir(second.Dir), marker)); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(t.Context(), data, src); err == nil {
		t.Fatal("accepted an incomplete version")
	}
}

func TestManifestComponentsAndTrust(t *testing.T) {
	for _, kind := range []string{"hook", "stdio", "http"} {
		t.Run(kind, func(t *testing.T) {
			src := fixture(t)
			switch kind {
			case "hook":
				put(t, src, "plugin.json", strings.TrimSuffix(fixtureManifest, "}")+`,"extensions":{"com.openai":{"hooks":"./settings/events.json"}}}`)
				put(t, src, "settings/events.json", `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"echo check"}]}]}}`)
			case "stdio":
				put(t, src, "mcp.json", `{"mcpServers":{"clock":{"command":"/bin/date","args":["-u"],"env":{"TZ":"UTC"}}}}`)
			case "http":
				put(t, src, "mcp.json", `{"mcpServers":{"clock":{"url":"https://example.invalid/mcp","headers":{"X-Plugin":"sample"}}}}`)
			}
			v, err := Install(t.Context(), t.TempDir(), src)
			if err != nil || v.NeedsTrustQuestion() != (kind != "http") {
				t.Fatalf("installed: %+v, %v", v, err)
			}
			if kind == "hook" {
				if len(v.Hooks) != 1 || v.Hooks[0].Origin != hooks.Plugin || v.Hooks[0].Command != "echo check" {
					t.Fatalf("hook: %+v", v.Hooks)
				}
			} else {
				if len(v.Servers) != 1 || v.Servers[0].Transport != kind || v.Servers[0].Origin != "plugin" || v.Servers[0].Cwd != v.Dir {
					t.Fatalf("server: %+v", v.Servers)
				}
				s := v.Servers[0]
				if kind == "stdio" && (s.Command != "/bin/date" || !slices.Equal(s.Args, []string{"-u"}) || !slices.Equal(s.Env, []string{"TZ=UTC"})) ||
					kind == "http" && (s.URL != "https://example.invalid/mcp" || s.Headers["X-Plugin"] != "sample") {
					t.Fatalf("definition: %+v", s)
				}
			}
		})
	}
}

func TestInstallRefusesUnsafeOrExecutablePackagesWithoutPublishing(t *testing.T) {
	for _, tc := range []struct{ file, body, reason string }{
		{"plugin.json", strings.TrimSuffix(fixtureManifest, "}") + `,"entrypoint":"index.ts"}`, "JavaScript"},
		{"plugin.json", strings.TrimSuffix(fixtureManifest, "}") + `,"entry":"npm run activate"}`, "JavaScript"},
		{"package.json", `{"main":"index.mjs"}`, "JavaScript"},
		{"package.json", `{"scripts":{"start":"node plugin.js"}}`, "JavaScript"},
		{"plugin.json", strings.Replace(fixtureManifest, "sample", "../other", 1), "name"},
		{"plugin.json", strings.TrimSuffix(fixtureManifest, "}") + `,"extensions":{"fyi.biv":{"hooks":"../outside"}}}`, "inside"},
		{"mcp.json", `{"mcpServers":{"a":{"url":"https://example.invalid","command":"/bin/date"}}}`, "either"},
		{"escape", "", "escape"},
	} {
		src, data := fixture(t), t.TempDir()
		if tc.file == "escape" {
			if err := os.Symlink(t.TempDir(), filepath.Join(src, tc.file)); err != nil {
				t.Fatal(err)
			}
		} else {
			put(t, src, tc.file, tc.body)
		}
		if _, err := Install(t.Context(), data, src); err == nil || !strings.Contains(err.Error(), tc.reason) {
			t.Fatalf("accepted %s or wrong reason: %v", tc.body, err)
		}
		entries, err := os.ReadDir(filepath.Join(data, "plugins"))
		if err != nil || len(entries) != 0 {
			t.Fatalf("refusal published or leaked staging files: %v, %v", entries, err)
		}
	}
}

func TestInstallFromLocalBareGitURL(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	src, bare, data := fixture(t), filepath.Join(t.TempDir(), "local.git"), t.TempDir()
	git := func(args ...string) {
		t.Helper()
		r, err := launch.Run(ctx, launch.Spec{Path: "/usr/bin/git", Dir: src,
			Env:  []string{"PATH=/usr/bin:/bin", "HOME=" + src, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_ALLOW_PROTOCOL=file"},
			Args: args}, nil)
		if err != nil || r.ExitCode != 0 {
			t.Fatalf("git %s: %s / %v", args[0], r.Stderr, err)
		}
	}
	git("init", "--template=")
	git("add", "plugin.json", "skills")
	git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-m", "fixture")
	git("clone", "--bare", "--no-local", "--template=", "--", src, bare)
	t.Setenv("PATH", t.TempDir())
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "protocol.file.allow")
	t.Setenv("GIT_CONFIG_VALUE_0", "never")
	v, err := Install(ctx, data, (&url.URL{Scheme: "file", Path: bare}).String())
	if err != nil || !slices.Equal(v.Skills, []string{"one"}) {
		t.Fatalf("local git install: %+v, %v", v, err)
	}
	if _, err := os.Stat(filepath.Join(v.Dir, ".git")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("repository metadata in payload: %v", err)
	}
}

func TestStandaloneJSEntryIsNotMistakenForDeclarativeAssets(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "index.js", "export default {}")
	for _, source := range []string{dir, filepath.Join(dir, "index.js")} {
		if _, err := Install(t.Context(), t.TempDir(), source); !errors.Is(err, errJS) {
			t.Fatalf("standalone entry %s: %v", source, err)
		}
	}
	put(t, dir, "plugin.json", fixtureManifest)
	put(t, dir, "package.json", `{"scripts":{"test":"node test.js"}}`)
	if _, err := Install(t.Context(), t.TempDir(), dir); err != nil {
		t.Fatalf("unreferenced JavaScript asset treated as an entry: %v", err)
	}
}
