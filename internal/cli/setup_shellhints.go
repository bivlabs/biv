package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

const (
	shellHintsStart  = "# >>> Biv shell hints >>>"
	shellHintsEnd    = "# <<< Biv shell hints <<<"
	shellHintsRecord = "shell-hints"
	shellHintsTemp   = ".biv-shell-hints-"
)

var shellHintsBlocks = map[string]string{
	"zsh": "\n" + shellHintsStart + `
_biv_hints_load() {
  add-zsh-hook -d precmd _biv_hints_load
  unfunction _biv_hints_load
  command -v biv >/dev/null 2>&1 || return 0
  (( $+functions[compdef] )) || { autoload -Uz compinit && compinit -i; } 2>/dev/null
  local _biv_hints
  if _biv_hints=$(biv completion zsh 2>/dev/null); then eval "$_biv_hints" 2>/dev/null; fi
}
autoload -Uz add-zsh-hook && add-zsh-hook precmd _biv_hints_load
` + shellHintsEnd + "\n",
	"bash": "\n" + shellHintsStart + `
case $- in *i*)
  if [ -n "${BASH_VERSION:-}" ] && command -v biv >/dev/null 2>&1 && _biv_hints=$(biv completion bash 2>/dev/null); then eval "$_biv_hints" 2>/dev/null; fi
  unset _biv_hints ;;
esac
` + shellHintsEnd + "\n",
}

var shellHintsWords = map[string]setupLine{"added": setupHintsAdded, "unsupported": setupHintsUnsupported,
	"unavailable": setupHintsLeft}

func setupShellHints(env setupEnv) error {
	if env.signInOnly || env.reg.Directory != env.paths.bivCore {
		return nil
	}
	shell, file := shellHintsFile(os.Getenv)
	state, detail := "unsupported", "unsupported"
	if _, ok := shellHintsBlocks[shell]; ok && file != "" {
		shellHintsSweep(filepath.Dir(file), time.Now())
		state, detail = addShellHints(file, shell, filepath.Join(env.paths.config, shellHintsRecord), os.Geteuid(), env.shellHintsBeforeCheck)
	}
	env.report.set("shell-hints", state, "")
	env.report.Details["shell_hints"] = detail
	words, ok := shellHintsWords[detail]
	if !ok {
		words, ok = shellHintsWords[state]
	}
	if !ok {
		return nil
	}
	if strings.Contains(setupSay(env.talk.lang, words), "%s") {
		return talkTell(env.talk, words, shellHintsShown(file, os.Getenv("HOME")))
	}
	return talkTell(env.talk, words)
}

func shellHintsFile(getenv func(string) string) (shell, file string) {
	home := getenv("HOME")
	shell = filepath.Base(getenv("SHELL"))
	if !filepath.IsAbs(home) || getenv("SHELL") == "" {
		return shell, ""
	}
	switch shell {
	case "zsh":
		dir := getenv("ZDOTDIR")
		if !filepath.IsAbs(dir) {
			dir = home
		}
		return shell, filepath.Join(dir, ".zshrc")
	case "bash":
		for _, name := range []string{".bash_profile", ".bash_login", ".profile"} {
			if _, err := os.Lstat(filepath.Join(home, name)); err == nil {
				return shell, filepath.Join(home, name)
			}
		}
		return shell, filepath.Join(home, ".bash_profile")
	}
	return shell, ""
}

func addShellHints(file, shell, record string, euid int, beforeCheck func()) (state, detail string) {
	block := shellHintsBlocks[shell]
	added := shellHintsRecorded(record, file)
	info, err := os.Lstat(file)
	var before []byte
	mode := fs.FileMode(0o600)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		info = nil
	case err != nil:
		return "unavailable", "unreadable"
	default:
		if reason := shellHintsRefusal(info, euid); reason != "" {
			return "unavailable", reason
		}
		if before, err = os.ReadFile(file); err != nil {
			return "unavailable", "unreadable"
		}
		mode = info.Mode().Perm()
	}
	if bytes.Contains(before, []byte(shellHintsStart)) || bytes.Contains(before, []byte(shellHintsEnd)) {
		if from, to, ok := shellHintsInside(before); !ok || string(before[from:to]) != shellHintsInsideOf(block) {
			return "unavailable", "different_block"
		}
		if !added {
			shellHintsRemember(record, file)
		}
		return "ready", "kept"
	}
	if added {
		return "off", "removed"
	}
	if reason := shellHintsReplace(file, info, before, append(slices.Clip(before), block...), mode, beforeCheck); reason != "" {
		return "unavailable", reason
	}
	shellHintsRemember(record, file)
	return "ready", "added"
}

func shellHintsRefusal(info fs.FileInfo, euid int) string {
	stat, ok := info.Sys().(*syscall.Stat_t)
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		return "link"
	case !info.Mode().IsRegular():
		return "not_regular"
	case !ok || stat.Nlink != 1:
		return "hard_link"
	case int64(stat.Uid) != int64(euid):
		return "other_owner"
	}
	return ""
}

func shellHintsInside(text []byte) (from, to int, ok bool) {
	start, end := []byte(shellHintsStart), []byte(shellHintsEnd)
	from, to = bytes.Index(text, start)+len(start), bytes.Index(text, end)
	if bytes.Count(text, start) != 1 || bytes.Count(text, end) != 1 || to < from {
		return 0, 0, false
	}
	return from, to, true
}

func shellHintsInsideOf(block string) string {
	from, to, _ := shellHintsInside([]byte(block))
	return block[from:to]
}

func shellHintsSweep(dir string, now time.Time) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), shellHintsTemp) || !e.Type().IsRegular() {
			continue
		}
		if info, err := e.Info(); err == nil && now.Sub(info.ModTime()) > time.Hour {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

func shellHintsReplace(file string, info fs.FileInfo, before, content []byte, mode fs.FileMode, beforeCheck func()) string {
	tmp, err := os.CreateTemp(filepath.Dir(file), shellHintsTemp+"*")
	if err != nil {
		return "write_failed"
	}
	name := tmp.Name()
	_, werr := tmp.Write(content)
	if err := errors.Join(werr, tmp.Sync(), tmp.Close(), os.Chmod(name, mode)); err != nil {
		os.Remove(name)
		return "write_failed"
	}
	if beforeCheck != nil {
		beforeCheck()
	}
	now, err := os.Lstat(file)
	switch {
	case info == nil && !errors.Is(err, fs.ErrNotExist),
		info != nil && (err != nil || !os.SameFile(info, now) || !now.Mode().IsRegular()):
		os.Remove(name)
		return "changed"
	case info != nil:
		if current, err := os.ReadFile(file); err != nil || !bytes.Equal(current, before) {
			os.Remove(name)
			return "changed"
		}
	}
	if err := os.Rename(name, file); err != nil {
		os.Remove(name)
		return "write_failed"
	}
	return ""
}

func shellHintsRecorded(record, file string) bool {
	data, err := os.ReadFile(record)
	return err == nil && slices.Contains(strings.Split(string(data), "\n"), file)
}

func shellHintsRemember(record, file string) {
	f, err := os.OpenFile(record, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintln(f, file)
}

func shellHintsShown(file, home string) string {
	if rel, err := filepath.Rel(home, file); err == nil && filepath.IsAbs(home) && !strings.HasPrefix(rel, "..") {
		return "~/" + rel
	}
	return file
}
