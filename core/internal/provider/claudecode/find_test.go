package claudecode_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/bivlabs/biv/core/internal/provider/claudecode"
)

func init() {
	for _, name := range []string{"PATH", "HOME"} {
		if err := os.Setenv(name, "/var/empty"); err != nil {
			panic(err)
		}
	}
}

func bareHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	return home
}

func putClaude(t *testing.T, place ...string) string {
	t.Helper()
	link := filepath.Join(place...)
	file := filepath.Join(t.TempDir(), "claude-code")
	script := "#!/bin/sh\n[ \"$1\" = --version ] && echo '2.1.355 (Claude Code)' && exit 0\necho '{\"loggedIn\":false}'\nexit 1\n"
	if err := errors.Join(os.WriteFile(file, []byte(script), 0o755), os.MkdirAll(filepath.Dir(link), 0o755), os.Symlink(file, link)); err != nil {
		t.Fatal(err)
	}
	return link
}

func finds(t *testing.T, settings claudecode.Settings, want string) {
	t.Helper()
	status := claudecode.Inspect(t.Context(), t.TempDir(), settings)
	if !status.Installed || status.Executable != want || status.Version != "2.1.355 (Claude Code)" || status.SignIn.Argv[0] != want || status.InstallURL != "" {
		t.Fatalf("want %s, found %+v", want, status)
	}
	if kept, err := claudecode.EnableSettings(settings, "", true); err != nil || kept != (claudecode.Settings{Enabled: true, Executable: want}) {
		t.Fatalf("turning the route on kept %+v, want %s: %v", kept, want, err)
	}
}

func TestClaudeCodeIsFoundWhereItsInstallersPutIt(t *testing.T) {
	for _, place := range []string{
		".local/bin/claude",
		".claude/local/claude",
		".nvm/versions/node/v22.12.0/bin/claude",
		".local/share/fnm/node-versions/v22.12.0/installation/bin/claude",
		"Library/Application Support/fnm/node-versions/v22.12.0/installation/bin/claude",
		".volta/bin/claude",
		".asdf/shims/claude",
		".local/share/mise/shims/claude",
		".npm-global/bin/claude",
		"Library/pnpm/claude",
		".bun/bin/claude",
	} {
		t.Run(place, func(t *testing.T) {
			home := bareHome(t)
			if status := claudecode.Inspect(t.Context(), home, claudecode.Settings{}); status.Installed || status.InstallURL == "" {
				t.Fatalf("before the install: %+v", status)
			}
			finds(t, claudecode.Settings{}, putClaude(t, home, place))
		})
	}
}

func TestTheClaudeCodeOnPathComesFirstThenTheNodeCopyInstalledLast(t *testing.T) {
	home := bareHome(t)
	copies := []string{putClaude(t, home, ".nvm/versions/node/v9.11.2/bin/claude"), putClaude(t, home, ".nvm/versions/node/v22.12.0/bin/claude")}
	for _, last := range copies {
		for _, link := range copies {
			at := time.Now().Add(-time.Hour)
			if link == last {
				at = time.Now()
			}
			stamp := unix.NsecToTimespec(at.UnixNano())
			if err := unix.UtimesNanoAt(unix.AT_FDCWD, link, []unix.Timespec{stamp, stamp}, unix.AT_SYMLINK_NOFOLLOW); err != nil {
				t.Fatal(err)
			}
		}
		finds(t, claudecode.Settings{}, last)
	}
	if err := os.Remove(copies[1]); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, "gone"), copies[1]); err != nil {
		t.Fatal(err)
	}
	finds(t, claudecode.Settings{}, copies[0])
	finds(t, claudecode.Settings{}, putClaude(t, os.Getenv("PATH"), "claude"))
}

func TestAKeptClaudeCodeThatIsGoneGivesWayToTheOneThereIs(t *testing.T) {
	home := bareHome(t)
	kept := claudecode.Settings{Enabled: true, Executable: putClaude(t, home, ".nvm/versions/node/v20.1.0/bin/claude")}
	c, _, _ := client(t, "plain", func(config *claudecode.Config) { config.Executable = kept.Executable })
	now := putClaude(t, home, ".local/bin/claude")
	finds(t, kept, kept.Executable)
	if got := c.SignInCommand(); !strings.Contains(got, " "+kept.Executable+" ") {
		t.Fatalf("the route left the one kept: %s", got)
	}
	if err := os.RemoveAll(filepath.Join(home, ".nvm")); err != nil {
		t.Fatal(err)
	}
	finds(t, kept, now)
	if got := c.SignInCommand(); !strings.Contains(got, " "+now+" ") {
		t.Fatalf("the route still runs the one that is gone: %s", got)
	}
	if _, err := claudecode.EnableSettings(kept, kept.Executable, true); !errors.Is(err, claudecode.ErrNotInstalled) {
		t.Fatalf("a named path that is not there: %v", err)
	}
	if err := os.Remove(now); err != nil {
		t.Fatal(err)
	}
	if status := claudecode.Inspect(t.Context(), home, kept); status.Installed || status.Executable != kept.Executable {
		t.Fatalf("with none left: %+v", status)
	}
}
