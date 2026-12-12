package serveenv_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/serveenv"
)

const serveEnvHome = "/Users/fixture"

func serveEnvRoot(t *testing.T, folders []string, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for _, folder := range folders {
		if err := os.MkdirAll(filepath.Join(root, folder), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, content := range files {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestBuildGivesOneEnvironmentWhateverStartedTheEngine(t *testing.T) {
	root := serveEnvRoot(t, []string{
		serveEnvHome + "/.biv/bin", serveEnvHome + "/.local/bin", serveEnvHome + "/go/bin",
		"opt/homebrew/bin", "usr/local/bin", "usr/bin", "bin", "usr/sbin", "sbin",
		"Library/Apple/usr/bin", "usr/local/go/bin", serveEnvHome + "/.tool/shims",
	}, map[string]string{
		"etc/paths":             "/usr/local/bin\n/usr/bin\n/bin\n\n/usr/sbin\n/sbin\n/missing/folder\n",
		"etc/paths.d/10-go":     "/usr/local/go/bin\n",
		"etc/paths.d/05-apple":  "/Library/Apple/usr/bin\n",
		"etc/paths.d/20-repeat": "/usr/bin\n/opt/homebrew/bin/\n",
	})
	common := []string{
		"HOME=" + serveEnvHome, "USER=fixture", "LOGNAME=fixture", "SHELL=/bin/zsh",
		"TMPDIR=/var/folders/xy/fixture/T/", "SSH_AUTH_SOCK=/private/tmp/com.apple.launchd.fixture/Listeners",
		"__CF_USER_TEXT_ENCODING=0x1F5:0x0:0x0",
	}
	agent := append(slices.Clone(common),
		"PATH="+serveEnvHome+"/.tool/shims:/opt/homebrew/bin:/usr/bin:/bin",
		"BASH_ENV="+serveEnvHome+"/.tool/env.sh", "ENV="+serveEnvHome+"/.tool/env.sh",
		"GH_TOKEN=ghp"+"_"+strings.Repeat("a", 36), "BIV_INSTALL_PIN=fixture-pin", "BIV_SETUP_FROM_INSTALLER=1",
		"TZ=UTC", "LANG=ko_KR.UTF-8", "LC_ALL=C", "HTTPS_PROXY=http://127.0.0.1:9", "NODE_OPTIONS=--require=x")
	launchd := append(slices.Clone(common), "PATH=/usr/bin:/bin:/usr/sbin:/sbin")
	terminal := append(slices.Clone(common), "PATH=/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin",
		"LANG=en_US.UTF-8", "TERM=xterm-256color", "SHLVL=1", "PWD="+serveEnvHome, "OLDPWD=/")
	want := []string{
		"HOME=" + serveEnvHome,
		"LC_CTYPE=UTF-8",
		"LOGNAME=fixture",
		"PATH=" + strings.Join([]string{serveEnvHome + "/.biv/bin", serveEnvHome + "/.local/bin", "/opt/homebrew/bin",
			"/usr/local/bin", "/usr/bin", "/bin", "/usr/sbin", "/sbin", "/Library/Apple/usr/bin", "/usr/local/go/bin",
			serveEnvHome + "/go/bin"}, ":"),
		"SHELL=/bin/zsh",
		"SSH_AUTH_SOCK=/private/tmp/com.apple.launchd.fixture/Listeners",
		"TMPDIR=/var/folders/xy/fixture/T/",
		"USER=fixture",
		"__CF_USER_TEXT_ENCODING=0x1F5:0x0:0x0",
	}
	for name, start := range map[string][]string{"agent session": agent, "login item": launchd, "terminal": terminal} {
		if got := serveenv.Build(start, serveEnvHome, root); !slices.Equal(got, want) {
			t.Errorf("%s:\n got %q\nwant %q", name, got, want)
		}
	}
}

func TestBuildStandsInForAMissingEtcPaths(t *testing.T) {
	root := serveEnvRoot(t, []string{"usr/bin", "bin", "sbin"}, nil)
	want := []string{"HOME=" + serveEnvHome, "LC_CTYPE=UTF-8", "PATH=/usr/bin:/bin:/sbin"}
	if got := serveenv.Build(nil, serveEnvHome, root); !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}
