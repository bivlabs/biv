package release

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func releaseScriptRepo(t *testing.T) string {
	t.Helper()
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if repo, err = filepath.EvalSymlinks(repo); err != nil {
		t.Fatal(err)
	}
	return repo
}

func TestReleaseDryRun(t *testing.T) {
	repo := releaseScriptRepo(t)
	work, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.Symlink("/usr/bin/dirname", filepath.Join(bin, "dirname")); err != nil {
		t.Fatal(err)
	}
	const identity = "Developer ID Application: Example (TESTTEAM01)"
	cmd := exec.CommandContext(t.Context(), "/bin/sh", filepath.Join(repo, "helper", "macos", "release.sh"), "--dry-run", "dist", "install-biv.sh")
	cmd.Dir = work
	cmd.Env = []string{"PATH=" + bin, "BIV_TEAM_ID=TESTTEAM01", "BIV_RELEASE_IDENTITY=" + identity}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	const programs = "[./.release-preview/arm64]"
	build := "env [GOOS=darwin] [GOARCH=arm64] [CGO_ENABLED=0] [GOWORK=off] [go] [build] [-C] "
	want := []string{
		"mkdir [-p] " + programs,
		build + "[" + repo + "] [-trimpath] [-ldflags=-s -w] [-o] [./.release-preview/arm64/biv] [./cmd/biv]",
		build + "[" + repo + "/core] [-trimpath] [-ldflags=-s -w] [-o] [./.release-preview/arm64/biv-core] [./cmd/biv-core]",
		repo + "/helper/macos/build.sh [--unsigned] [./.release-preview/arm64/biv-computer]",
		repo + "/helper/macos/build.sh [biv-video] [--unsigned] [./.release-preview/arm64/biv-video]",
		"strip [-S] [./.release-preview/arm64/biv-computer] [./.release-preview/arm64/biv-video]",
	}
	for _, name := range []string{"biv", "biv-core", "biv-computer", "biv-video"} {
		want = append(want, "codesign [--force] [--options] [runtime] [--timestamp=none] [--identifier] ["+name+"] [--sign] ["+identity+"] [./.release-preview/arm64/"+name+"]")
	}
	const documents = "[./.release-preview/documents.test]"
	want = append(want,
		repo+"/helper/macos/nopaths.sh [./.release-preview/arm64/biv] [./.release-preview/arm64/biv-core] [./.release-preview/arm64/biv-computer] [./.release-preview/arm64/biv-video]",
		"env [GOOS=darwin] [GOARCH=arm64] [CGO_ENABLED=0] [GOWORK=off] [go] [test] [-C] ["+repo+"/core] [-c] [-o] "+documents+" [./internal/documents]",
		"codesign [--force] [--options] [runtime] [--timestamp=none] [--identifier] [documents.test] [--sign] ["+identity+"] "+documents,
		"env [-C] ["+repo+"/core/internal/documents] "+documents)
	want = append(want, "env [GOWORK=off] [go] [run] [-C] ["+repo+"] [./internal/release/cmd/bundle] [-from] [./.release-preview] [-dir] ["+work+"/dist]"+
		" [-installer] ["+work+"/install-biv.sh] [-script] ["+repo+"/install.sh] [-team] [TESTTEAM01]")
	if got := strings.Split(strings.TrimSpace(string(out)), "\n"); !slices.Equal(got, want) {
		t.Fatalf("unexpected dry run:\n%s", out)
	}
}

func TestReleaseNoPaths(t *testing.T) {
	repo, dir, home := releaseScriptRepo(t), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("PATH", "/usr/bin:/bin")
	for name, bytes := range map[string]string{
		"source": "\xff\x00" + repo + "/unit.o\x00",
		"user":   "\x80\x00" + home + "/unit.o\x00",
		"clean":  repo + "-other/unit.o\x00" + home + "-other/unit.o",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(bytes), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		files   []string
		refused []string
	}{
		{[]string{"source"}, []string{"source"}},
		{[]string{"user"}, []string{"user"}},
		{[]string{"clean"}, nil},
		{[]string{"source", "clean"}, []string{"source"}},
		{[]string{"source", "clean", "user"}, []string{"source", "user"}},
	} {
		t.Run(strings.Join(tc.files, "+"), func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), "/bin/sh", append([]string{filepath.Join(repo, "helper/macos/nopaths.sh")}, tc.files...)...)
			cmd.Dir = dir
			var stderr strings.Builder
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			wantStatus := 0
			if len(tc.refused) > 0 {
				wantStatus = 1
			}
			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != wantStatus || len(out) != 0 {
				t.Fatalf("want exit %d and no stdout; got %v, stdout %q, stderr %q", wantStatus, err, out, stderr.String())
			}
			lines := strings.SplitAfter(stderr.String(), "\n")
			if len(lines) != len(tc.refused)+1 || lines[len(lines)-1] != "" {
				t.Fatalf("want one line per refused file %v; got %q", tc.refused, stderr.String())
			}
			for i, file := range tc.refused {
				if !strings.Contains(lines[i], file) || strings.Contains(lines[i], "clean") {
					t.Errorf("diagnostic for %s: %q", file, lines[i])
				}
			}
		})
	}
}
