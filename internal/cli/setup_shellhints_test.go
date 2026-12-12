package cli

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/activation"
)

func shellHintsCase(t *testing.T, shell string) (home string, env setupEnv, out *bytes.Buffer) {
	t.Helper()
	home, config, data := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ZDOTDIR", home)
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("SHELL", shell)
	report := newSetupReceipt()
	out = &bytes.Buffer{}
	env = setupEnv{ctx: t.Context(), reg: activation.Registration{Directory: data}, talk: &setupTalk{out: out, lang: "en"}, report: &report,
		paths: localPaths{config: config, bivCore: data}}
	return home, env, out
}

func shellHintsRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func shellHintsRow(t *testing.T, env setupEnv, state, detail string) {
	t.Helper()
	if err := setupShellHints(env); err != nil {
		t.Fatal(err)
	}
	if got := env.report.Components["shell-hints"]; got != (setupComponent{State: state}) || env.report.Details["shell_hints"] != detail ||
		env.report.Next != "" {
		t.Fatalf("row %+v detail %q next %q, want %s %s", got, env.report.Details["shell_hints"], env.report.Next, state, detail)
	}
}

func shellHintsLines(out *bytes.Buffer) int {
	n := 0
	for line := range strings.Lines(out.String()) {
		if !strings.HasPrefix(line, "    ") {
			n++
		}
	}
	out.Reset()
	return n
}

func TestShellHintsAddedOnceAndKeptEveryByte(t *testing.T) {
	for _, tc := range []struct {
		shell, file string
		before      []byte
	}{
		{"/bin/zsh", ".zshrc", []byte("export FIRST=1\n# no newline at the end")},
		{"/bin/zsh", ".zshrc", nil},
		{"/bin/bash", ".profile", []byte("export FIRST=1\n")},
		{"/usr/local/bin/bash", ".bash_profile", nil},
	} {
		t.Run(tc.shell+tc.file, func(t *testing.T) {
			home, env, out := shellHintsCase(t, tc.shell)
			path := filepath.Join(home, tc.file)
			mode := os.FileMode(0o600)
			if tc.before != nil {
				mode = 0o640
				if err := os.WriteFile(path, tc.before, mode); err != nil {
					t.Fatal(err)
				}
			}
			shellHintsRow(t, env, "ready", "added")
			want := append(bytes.Clone(tc.before), shellHintsBlocks[filepath.Base(tc.shell)]...)
			first, err := os.Lstat(path)
			if err != nil {
				t.Fatal(err)
			}
			if got := shellHintsRead(t, path); !bytes.Equal(got, want) || first.Mode().Perm() != mode ||
				shellHintsLines(out) != 1 {
				t.Fatalf("file %q mode %v", got, first.Mode())
			}
			report := newSetupReceipt()
			env.report = &report
			shellHintsRow(t, env, "ready", "kept")
			second, err := os.Lstat(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(shellHintsRead(t, path), want) || !os.SameFile(first, second) || !second.ModTime().Equal(first.ModTime()) ||
				shellHintsLines(out) != 0 || strings.Count(string(want), shellHintsStart) != 1 {
				t.Fatal("second setup changed the file or said something")
			}
		})
	}
}

func TestShellHintsLeaveTheFileAsItWas(t *testing.T) {
	for _, tc := range []struct {
		name, detail string
		prepare      func(t *testing.T, path string, env *setupEnv)
	}{
		{"link", "link", func(t *testing.T, path string, env *setupEnv) {
			target := filepath.Join(t.TempDir(), "zshrc")
			if err := os.WriteFile(target, []byte("export A=1\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}
		}},
		{"folder", "not_regular", func(t *testing.T, path string, env *setupEnv) {
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
		}},
		{"hard link", "hard_link", func(t *testing.T, path string, env *setupEnv) {
			if err := os.WriteFile(path, []byte("export A=1\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Link(path, path+".copy"); err != nil {
				t.Fatal(err)
			}
		}},
		{"different block", "different_block", func(t *testing.T, path string, env *setupEnv) {
			body := "export A=1\n" + shellHintsStart + "\necho mine\n" + shellHintsEnd + "\n"
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"block of a build before release", "different_block", func(t *testing.T, path string, env *setupEnv) {
			body := "export A=1\n" + shellHintsStart + `
if command -v biv >/dev/null 2>&1; then
  (( $+functions[compdef] )) || { autoload -Uz compinit && compinit -i; } 2>/dev/null
  if _biv_hints=$(biv completion zsh 2>/dev/null); then eval "$_biv_hints" 2>/dev/null; fi
  unset _biv_hints
fi
` + shellHintsEnd + "\nexport Z=2\n"
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"two blocks", "different_block", func(t *testing.T, path string, env *setupEnv) {
			if err := os.WriteFile(path, []byte(shellHintsBlocks["zsh"]+shellHintsBlocks["zsh"]), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"changed meanwhile", "changed", func(t *testing.T, path string, env *setupEnv) {
			if err := os.WriteFile(path, []byte("export A=1\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			env.shellHintsBeforeCheck = func() {
				if err := os.WriteFile(path, []byte("export B=2\n"), 0o600); err != nil {
					t.Error(err)
				}
			}
		}},
		{"unwritable folder", "write_failed", func(t *testing.T, path string, env *setupEnv) {
			if os.Geteuid() == 0 {
				t.Skip("root writes into a read-only folder")
			}
			if err := os.WriteFile(path, []byte("export A=1\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Dir(path)
			if err := os.Chmod(dir, 0o500); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(dir, 0o700) })
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, env, out := shellHintsCase(t, "/bin/zsh")
			dir := t.TempDir()
			t.Setenv("ZDOTDIR", dir)
			path := filepath.Join(dir, ".zshrc")
			tc.prepare(t, path, &env)
			before, err := os.Lstat(path)
			if err != nil {
				t.Fatal(err)
			}
			var content []byte
			if before.Mode().IsRegular() || before.Mode()&os.ModeSymlink != 0 {
				content = shellHintsRead(t, path)
			}
			shellHintsRow(t, env, "unavailable", tc.detail)
			after, err := os.Lstat(path)
			if err != nil {
				t.Fatal(err)
			}
			if tc.detail == "changed" {
				content = []byte("export B=2\n")
			}
			if !os.SameFile(before, after) || after.Mode() != before.Mode() || content != nil && !bytes.Equal(shellHintsRead(t, path), content) {
				t.Fatal("the start-up file changed")
			}
			if left, err := filepath.Glob(filepath.Join(dir, shellHintsTemp+"*")); err != nil || len(left) != 0 {
				t.Fatal("left behind:", left, err)
			}
			if shellHintsLines(out) != 1 {
				t.Fatal("want one line")
			}
		})
	}
}

func TestShellHintsOtherShellsRemovedBlocksAndOtherProfiles(t *testing.T) {
	for _, shell := range []string{"/usr/local/bin/fish", "/bin/sh", ""} {
		home, env, out := shellHintsCase(t, shell)
		shellHintsRow(t, env, "unsupported", "unsupported")
		if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 || shellHintsLines(out) != 1 {
			t.Fatal(shell, entries, err)
		}
	}

	home, env, out := shellHintsCase(t, "/bin/zsh")
	shellHintsRow(t, env, "ready", "added")
	path := filepath.Join(home, ".zshrc")
	if err := os.WriteFile(path, []byte("export MINE=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	report := newSetupReceipt()
	env.report = &report
	shellHintsRow(t, env, "off", "removed")
	if !bytes.Equal(shellHintsRead(t, path), []byte("export MINE=1\n")) || shellHintsLines(out) != 0 {
		t.Fatal("a removed block came back")
	}

	for name, change := range map[string]func(*setupEnv){
		"other profile": func(env *setupEnv) { env.reg.Directory = t.TempDir() },
		"sign-in only":  func(env *setupEnv) { env.signInOnly = true },
	} {
		home, env, out := shellHintsCase(t, "/bin/zsh")
		change(&env)
		if err := setupShellHints(env); err != nil {
			t.Fatal(err)
		}
		if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 || out.Len() != 0 ||
			env.report.Components["shell-hints"].State != "unchecked" {
			t.Fatal(name, entries, err)
		}
	}

	_, env, out = shellHintsCase(t, "/bin/bash")
	env.talk.quiet = true
	shellHintsRow(t, env, "ready", "added")
	if out.Len() != 0 {
		t.Fatal("json mode printed a line")
	}
}

func TestShellHintsRowIsInTheReceiptAndNeverNext(t *testing.T) {
	r := newSetupReceipt()
	if len(r.Components) != 11 || r.Components["shell-hints"].State != "unchecked" || setupRows[len(setupRows)-1].id != "shell-hints" {
		t.Fatal(r.Components)
	}
	for _, state := range []string{"unavailable", "unsupported", "off", "ready"} {
		r.set("shell-hints", state, "")
		if r.Next != "" {
			t.Fatal(state, r.Next)
		}
	}
}

func shellHintsShell(t *testing.T, shell, block, script string, biv string) (stdout, stderr string) {
	t.Helper()
	if _, err := os.Stat(shell); err != nil {
		t.Skip(shell, " is not on this system")
	}
	home, bin := t.TempDir(), t.TempDir()
	rc := filepath.Join(home, "block")
	if err := os.WriteFile(rc, []byte(block), 0o600); err != nil {
		t.Fatal(err)
	}
	if biv != "" {
		if err := os.WriteFile(filepath.Join(bin, "biv"), []byte(biv), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	args := []string{"--noprofile", "--norc", "-i", "-c"}
	if filepath.Base(shell) == "zsh" {
		args = []string{"-f", "-i", "-c"}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, shell, append(args, strings.ReplaceAll(script, "RC", rc))...)
	cmd.Env = []string{"HOME=" + home, "ZDOTDIR=" + home, "PATH=" + bin + ":/usr/bin:/bin", "TERM=dumb"}
	var out, errs bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(""), &out, &errs
	if err := cmd.Run(); err != nil {
		t.Fatalf("%s: %v: %s %s", shell, err, out.String(), errs.String())
	}
	return out.String(), errs.String()
}

const shellHintsPrompt = `for _biv_test_f in $precmd_functions; do $_biv_test_f; done`

func shellHintsCompletionBiv(t *testing.T, shell string) string {
	t.Helper()
	var script bytes.Buffer
	if err := (command{io: Streams{Out: &script}}).completion(shell); err != nil {
		t.Fatal(err)
	}
	scriptFile := filepath.Join(t.TempDir(), "completion")
	if err := os.WriteFile(scriptFile, script.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return "#!/bin/sh\n[ \"$1 $2\" = 'completion " + shell + "' ] && exec cat '" + scriptFile + "'\nexit 9\n"
}

func TestShellHintsBlockIsQuietWithoutBivAndCompletesWithIt(t *testing.T) {
	for _, shell := range []string{"bash", "zsh"} {
		t.Run(shell, func(t *testing.T) {
			path := "/bin/" + shell
			block := shellHintsBlocks[shell]
			load := ". RC"
			if shell == "zsh" {
				load = ". RC; " + shellHintsPrompt
			}
			wantOut, wantErr := shellHintsShell(t, path, block, "echo rc=$?", "")
			for name, biv := range map[string]string{
				"no biv":         "",
				"failing biv":    "#!/bin/sh\necho broken >&2\necho 'if then (('\nexit 3\n",
				"silent biv":     "#!/bin/sh\nexit 0\n",
				"other commands": "#!/bin/sh\n[ \"$1\" = completion ] || echo ran \"$@\"\n",
			} {
				stdout, stderr := shellHintsShell(t, path, block, load+"; echo rc=$?", biv)
				if stdout != wantOut || stderr != wantErr || wantOut != "rc=0\n" {
					t.Fatalf("%s: stdout %q stderr %q, want %q %q", name, stdout, stderr, wantOut, wantErr)
				}
			}
			check := `. RC; COMP_WORDS=(biv con); COMP_CWORD=1; _biv_complete; printf '%s\n' "${COMPREPLY[@]}"`
			want := "config\n"
			if shell == "zsh" {
				check, want = load+`; print -r -- "${_comps[biv]} ${#precmd_functions} $+functions[_biv_hints_load]"`, "_biv_complete 0 0\n"
			}
			if stdout, stderr := shellHintsShell(t, path, block, check, shellHintsCompletionBiv(t, shell)); stdout != want || stderr != wantErr {
				t.Fatalf("completion: stdout %q stderr %q", stdout, stderr)
			}
		})
	}
}

func TestShellHintsZshCompletionOutlivesALaterCompinit(t *testing.T) {
	biv := shellHintsCompletionBiv(t, "zsh")
	for name, rc := range map[string]string{
		"later compinit":   shellHintsBlocks["zsh"] + "autoload -Uz compinit; compinit\n",
		"earlier compinit": "autoload -Uz compinit; compinit\n" + shellHintsBlocks["zsh"],
		"no compinit":      shellHintsBlocks["zsh"],
	} {
		stdout, stderr := shellHintsShell(t, "/bin/zsh", rc, ". RC; "+shellHintsPrompt+`; print -r -- "${_comps[biv]} $+functions[compdef]"`, biv)
		if stdout != "_biv_complete 1\n" || stderr != "" {
			t.Fatalf("%s: stdout %q stderr %q", name, stdout, stderr)
		}
	}
}

func TestShellHintsRefuseAFileAnotherUserOwns(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	path, record := filepath.Join(dir, ".zshrc"), filepath.Join(t.TempDir(), shellHintsRecord)
	if err := os.WriteFile(path, []byte("export A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if state, detail := addShellHints(path, "zsh", record, os.Geteuid()+1, nil); state != "unavailable" || detail != "other_owner" {
		t.Fatal(state, detail)
	}
	after, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, after) || !bytes.Equal(shellHintsRead(t, path), []byte("export A=1\n")) {
		t.Fatal("the start-up file changed", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatal("left behind:", entries, err)
	}
	if got := shellHintsRefusal(info, os.Geteuid()); got != "" {
		t.Fatal("refused the file of the user running setup:", got)
	}
	if got := shellHintsRefusal(info, os.Geteuid()+1); got != "other_owner" {
		t.Fatal("took over another user's file:", got)
	}
}

func TestShellHintsSweepStaleTemporaryFiles(t *testing.T) {
	home, env, _ := shellHintsCase(t, "/bin/zsh")
	old := time.Now().Add(-2 * time.Hour)
	files := map[string]bool{shellHintsTemp + "stale": false, shellHintsTemp + "fresh": true, ".other-stale": true}
	for name := range files {
		path := filepath.Join(home, name)
		if err := os.WriteFile(path, []byte("copy"), 0o600); err != nil {
			t.Fatal(err)
		}
		if name != shellHintsTemp+"fresh" {
			if err := os.Chtimes(path, old, old); err != nil {
				t.Fatal(err)
			}
		}
	}
	folder := filepath.Join(home, shellHintsTemp+"folder")
	if err := os.Mkdir(folder, 0o700); err != nil || os.Chtimes(folder, old, old) != nil {
		t.Fatal("cannot make the folder", err)
	}
	files[shellHintsTemp+"folder"] = true
	shellHintsRow(t, env, "ready", "added")
	for name, stays := range files {
		if _, err := os.Lstat(filepath.Join(home, name)); stays != (err == nil) {
			t.Fatal(name, err)
		}
	}
}
