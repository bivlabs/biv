package cli

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var setupTalkLines = map[string]setupLine{
	"title": talkTitleLine, "core": setupCoreRunning, "skills": setupSkillsRegistered, "git": setupGitReady,
	"claude-code-missing": claudeCodeMissing, "claude-code-old": claudeCodeOld,
	"apps": setupAppsChecked, "deps-fetching": setupDepsFetching, "deps-downloaded": setupDepsDownloaded,
	"deps-here": setupDepsHere, "python-fetching": setupPythonFetching, "python-ready": setupPythonReady,
	"hints-added": setupHintsAdded, "hints-unsupported": setupHintsUnsupported, "hints-left": setupHintsLeft,
	"login-on": setupLoginStartOn, "login-off": setupLoginStartOff,
}

const setupTalkRule = "────────────────────────────────"

func SetupSaid(lang, out string) (steps, rows []string) {
	type pattern struct {
		id   string
		mark setupEnter
		re   *regexp.Regexp
	}
	var patterns []pattern
	add := func(id string, mark setupEnter, words string) {
		first, _, _ := strings.Cut(words, "\n")
		re := regexp.MustCompile("^" + strings.ReplaceAll(regexp.QuoteMeta(first), "%s", ".+") + "$")
		patterns = append(patterns, pattern{id, mark, re})
	}
	for id, line := range setupTalkLines {
		if id != "title" {
			add(id, line.enter, setupSay(lang, line))
		}
	}
	i := 0
	if lang == "ko" {
		i = 1
	}
	for state, words := range codeChecksWords {
		mark := setupSaysNote
		switch state {
		case "before":
			mark = setupSaysStarting
		case "installed":
			mark = setupSaysDone
		}
		add("code-checks-"+state, mark, words[i])
	}
	marks := map[string]setupEnter{"✓ ": setupSaysDone, "→ ": setupSaysStarting, "· ": setupSaysNote}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	for n, line := range lines {
		switch {
		case line == "" || line == setupTalkRule || strings.HasPrefix(line, "    "):
		case !strings.HasPrefix(line, " "):
			if n+1 < len(lines) && lines[n+1] == setupTalkRule {
				steps = append(steps, "title")
			} else {
				rows = append(rows, line)
			}
		default:
			text := strings.TrimPrefix(line, "  ")
			mark := setupEnter(-1)
			for prefix, m := range marks {
				if rest, ok := strings.CutPrefix(text, prefix); ok {
					text, mark = rest, m
				}
			}
			id := "?" + line
			for _, p := range patterns {
				if p.re.MatchString(text) {
					if id = p.id; p.mark != mark {
						id = "!" + p.id
					}
				}
			}
			steps = append(steps, id)
		}
	}
	return steps, rows
}

func TestSetupTalkLinesHaveBothLanguages(t *testing.T) {
	for id, line := range setupTalkLines {
		if line.en == "" || line.ko == "" || strings.Count(line.en, "%s") != strings.Count(line.ko, "%s") ||
			strings.Count(line.en, "\n") != strings.Count(line.ko, "\n") {
			t.Errorf("%s: %q / %q", id, line.en, line.ko)
		}
	}
	for state, words := range codeChecksWords {
		if words[0] == "" || words[1] == "" || strings.Count(words[0], "%s") != strings.Count(words[1], "%s") {
			t.Errorf("code checks %s: %q", state, words)
		}
	}
}

func TestSetupColourOnlyOnATerminalThatAllowsIt(t *testing.T) {
	for _, tc := range []struct {
		env  map[string]string
		want bool
	}{
		{map[string]string{"TERM": "xterm-256color"}, true},
		{map[string]string{"TERM": "xterm-256color", "NO_COLOR": "1"}, false},
		{map[string]string{"TERM": "dumb"}, false},
		{map[string]string{}, false},
	} {
		getenv := func(key string) string { return tc.env[key] }
		if got := talkColourAllowed(getenv); got != tc.want {
			t.Errorf("%v: %t", tc.env, got)
		}
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	allow := func(key string) string { return map[string]string{"TERM": "xterm-256color"}[key] }
	if talkColour(w, allow) || talkColour(&bytes.Buffer{}, allow) {
		t.Fatal("colour off a terminal")
	}
	var out bytes.Buffer
	talk := &setupTalk{out: &out, lang: "en", colour: true}
	if err := talkTitle(talk); err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{talkTell(talk, setupCoreRunning), talkTell(talk, setupPythonFetching, "3.13", "25"),
		talkTell(talk, setupHintsUnsupported), talkTell(talk, setupLoginStartOn)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	codes := regexp.MustCompile(`\x1b\[([0-9;]*)m`).FindAllStringSubmatch(out.String(), -1)
	for _, code := range codes {
		if !slices.Contains([]string{"0", "1", "2", "32"}, code[1]) {
			t.Fatalf("escape %q", code[0])
		}
	}
	if len(codes) == 0 || strings.Count(out.String(), "\x1b") != len(codes) {
		t.Fatalf("%q", out.String())
	}
}

func TestSetupTalkSpacesQuestionsAndRows(t *testing.T) {
	var out bytes.Buffer
	talk := &setupTalk{out: &out, lang: "en"}
	in := bufio.NewReader(strings.NewReader("\n\n"))
	_ = talkTell(talk, setupCoreRunning)
	talkAsk(talk, in, setupChatGPTSignIn)
	fmt.Fprintln(talk.out, "page")
	talkQuestions(talk)
	talkAsk(talk, in, setupClaudeCodeSignIn)
	_ = talkTell(talk, setupAppsChecked)
	_ = talkGap(talk)
	fmt.Fprintln(talk.out, "row")
	want := "  ✓ " + setupCoreRunning.en + "\n\n" + setupChatGPTSignIn.en + "page\n" + setupClaudeCodeSignIn.en +
		"\n  ✓ " + setupAppsChecked.en + "\n\nrow\n"
	if out.String() != want {
		t.Fatalf("said %q\nwant %q", out.String(), want)
	}
	out.Reset()
	quiet := &setupTalk{out: &out, lang: "en", quiet: true}
	_ = talkTitle(quiet)
	_ = talkTell(quiet, setupCoreRunning)
	talkQuestions(quiet)
	_ = talkGap(quiet)
	if out.Len() != 0 {
		t.Fatalf("--json said %q", out.String())
	}
}

func TestCodeChecksSayNothingForAnOutcomeWithoutWords(t *testing.T) {
	var out bytes.Buffer
	env := setupEnv{talk: &setupTalk{out: &out, lang: "en"}}
	if err := codeChecksSay(env, "needs_tool", "rust"); err != nil || out.Len() != 0 {
		t.Fatalf("said %q, %v", out.String(), err)
	}
	if err := codeChecksSay(env, "not_managed", "rust"); err != nil || !strings.HasPrefix(out.String(), "  · ") {
		t.Fatalf("said %q, %v", out.String(), err)
	}
}
