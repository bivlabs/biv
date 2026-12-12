package release

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/release/fixture"
)

type talkInstaller struct {
	t        *testing.T
	dir, pin string
	env      []string
}

func newTalkInstaller(t *testing.T) talkInstaller {
	t.Helper()
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		t.Skip("the release is for Macs with Apple silicon")
	}
	t.Setenv("TMPDIR", t.TempDir())
	from, dir := t.TempDir(), filepath.Join(t.TempDir(), "release")
	fixture.Programs(t, from, `package main
import ("fmt"; "os")
func main() { fmt.Printf("biv %s from-installer=%s lang=%s\n", os.Args[1], os.Getenv("BIV_SETUP_FROM_INSTALLER"), os.Getenv("BIV_INSTALL_LANG")) }
`, "package main\nfunc main() {}\n")
	if _, err := Assemble(t.Context(), Options{From: from, Dir: dir, Installer: filepath.Join(t.TempDir(), "install.sh"),
		Script: "../../install.sh", Team: team}, fakeInspector{}); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(http.StripPrefix("/releases/latest/download/", http.FileServer(http.Dir(dir))))
	t.Cleanup(server.Close)
	cert, err := x509.ParseCertificate(server.TLS.Certificates[0].Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	ca := filepath.Join(t.TempDir(), "ca.pem")
	writeFixture(t, ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}))
	return talkInstaller{t: t, dir: dir, pin: digest(mustRead(t, filepath.Join(dir, "inventory.json"))),
		env: []string{"BIV_INSTALL_BASE=" + server.URL, "CURL_CA_BUNDLE=" + ca, "TMPDIR=" + os.Getenv("TMPDIR"),
			"SHELL=/bin/zsh", "PATH=" + t.TempDir(), "TERM=xterm-256color"}}
}

func talkRun(r talkInstaller, home, lang string, tty bool, args []string, extra ...string) (stdout, stderr string, err error) {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(r.t.Context(), time.Minute)
	defer cancel()
	argv := append([]string{"/bin/sh", "../../install.sh"}, args...)
	if tty {
		argv = append([]string{"/usr/bin/script", "-q", "/dev/null"}, argv...)
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = append(slices.Clone(r.env), append([]string{"HOME=" + home, "ZDOTDIR=" + home, "BIV_INVENTORY_SHA256=" + r.pin,
		"BIV_INSTALL_LANG=" + lang}, extra...)...)
	var out, errs strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errs
	err = cmd.Run()
	return out.String(), errs.String(), err
}

func talkMarks(out string) []string {
	var marks []string
	for i, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		switch {
		case i == 0 && line != "" && !strings.HasPrefix(line, " "):
			marks = append(marks, "T")
		case line == strings.Repeat("─", 32):
			marks = append(marks, "R")
		case strings.HasPrefix(line, "  ✓ "):
			marks = append(marks, "✓")
		case strings.HasPrefix(line, "  → "):
			marks = append(marks, "→")
		case line == "":
			marks = append(marks, "")
		default:
			marks = append(marks, ">")
		}
	}
	return marks
}

var talkHangul = regexp.MustCompile(`\p{Hangul}`)

func TestInstallerSaysEachStepInEitherLanguage(t *testing.T) {
	r := newTalkInstaller(t)
	steps := []string{"T", "R", "✓", "→", "✓", "✓", "✓"}
	for _, lang := range []string{"en", "ko"} {
		home := t.TempDir()
		handed := fmt.Sprintf("biv setup from-installer=1 lang=%s", lang)
		for _, tc := range []struct {
			name  string
			args  []string
			extra []string
			want  []string
		}{
			{"first install", nil, nil, append(slices.Clone(steps), "→", "", ">")},
			{"again", nil, nil, append(slices.Clone(steps), "→", "", ">")},
			{"no setup", nil, []string{"BIV_INSTALL_NO_SETUP=1"}, append(slices.Clone(steps), ">")},
			{"release folder", []string{"--source", r.dir}, []string{"BIV_INSTALL_NO_SETUP=1", "BIV_INSTALL_BASE=https://127.0.0.1:1"},
				[]string{"T", "R", "✓", "✓", "✓", "✓", ">"}},
		} {
			out, errs, err := talkRun(r, home, lang, false, tc.args, tc.extra...)
			lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
			if err != nil || errs != "" || !slices.Equal(talkMarks(out), tc.want) || strings.ContainsAny(out, "\x1b\r") ||
				tc.want[len(tc.want)-2] == "" && lines[len(lines)-1] != handed {
				t.Fatalf("%s %s: %v marks %q stderr %q:\n%s", lang, tc.name, err, talkMarks(out), errs, out)
			}
			for _, line := range lines[:len(tc.want)-1] {
				if line != "" && line != strings.Repeat("─", 32) && talkHangul.MatchString(line) != (lang == "ko") {
					t.Fatalf("%s %s: not in its language: %q", lang, tc.name, line)
				}
			}
			if tc.name == "first install" {
				t.Logf("%s:\n%s", lang, out)
			}
		}
	}
}

func TestInstallerFailsAndUndoesAsBefore(t *testing.T) {
	r := newTalkInstaller(t)
	said := map[string]string{}
	for _, lang := range []string{"en", "ko"} {
		home := t.TempDir()
		out, errs, err := talkRun(r, home, lang, false, nil, "BIV_INVENTORY_SHA256="+strings.Repeat("0", 64))
		if err == nil || !slices.Equal(talkMarks(out), []string{"T", "R"}) || strings.Count(errs, "\n") != 1 {
			t.Fatalf("%s: %v stdout %q stderr %q", lang, err, out, errs)
		}
		said[lang] = errs
		if _, errs, err := talkRun(r, home, lang, false, nil, "BIV_INSTALL_NO_SETUP=1"); err != nil {
			t.Fatal(err, errs)
		}
		if out, errs, err := talkRun(r, home, lang, false, []string{"--undo"}); err != nil || out != "" || errs != "" {
			t.Fatalf("undo: %v %q %q", err, out, errs)
		}
	}
	if said["en"] != said["ko"] {
		t.Fatalf("the error differs by language: %q", said)
	}
}

func TestInstallerColoursOnlyATerminalThatAllowsIt(t *testing.T) {
	r := newTalkInstaller(t)
	codes := regexp.MustCompile(`\x1b\[([0-9;]*)m`)
	for _, tc := range []struct {
		extra  []string
		colour bool
	}{
		{nil, true},
		{[]string{"NO_COLOR=1"}, false},
		{[]string{"TERM=dumb"}, false},
		{[]string{"TERM="}, false},
	} {
		out, _, err := talkRun(r, t.TempDir(), "en", true, nil, append([]string{"BIV_INSTALL_NO_SETUP=1"}, tc.extra...)...)
		found := codes.FindAllStringSubmatch(out, -1)
		if err != nil || (len(found) > 0) != tc.colour || strings.Count(out, "\x1b") != len(found) {
			t.Fatalf("%v: %v %q", tc.extra, err, out)
		}
		for _, code := range found {
			if !slices.Contains([]string{"0", "1", "2", "32"}, code[1]) {
				t.Fatalf("escape %q", code[0])
			}
		}
	}
}
