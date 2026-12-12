package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/bivlabs/biv/internal/activation"
)

var codeChecksMarkers = []struct {
	language string
	files    []string
}{
	{"go", []string{"go.mod"}},
	{"python", []string{"pyproject.toml", "requirements.txt", "setup.py", "Pipfile"}},
	{"typescript", []string{"package.json", "tsconfig.json"}},
	{"rust", []string{"Cargo.toml"}},
	{"c", []string{"CMakeLists.txt", "compile_commands.json"}},
	{"swift", []string{"Package.swift"}},
}

var codeChecksNames = map[string][2]string{"go": {"Go", "Go"}, "python": {"Python", "Python"},
	"typescript": {"JavaScript and TypeScript", "JavaScript와 TypeScript"}, "rust": {"Rust", "Rust"}, "c": {"C and C++", "C와 C++"},
	"swift": {"Swift", "Swift"}}

var codeChecksWords = map[string][2]string{
	"before":    {"Downloading %s code checker…", "%s 코드 검사 도구를 받는 중이에요…"},
	"installed": {"%s code checks are ready", "%s 코드 검사를 준비했어요"},
	"failed": {"Couldn't set up %s code checker\nBiv still works · run biv setup again later",
		"%s 코드 검사 도구를 준비하지 못했어요\nBiv는 그대로 쓸 수 있어요 · 나중에 biv setup을 다시 실행해요"},
	"needs_tool/go": {"%s code checks need a recent Go\nBiv doesn't install Go for you",
		"%s 코드 검사에는 최신 Go가 필요해요\nBiv가 대신 설치하지는 않아요"},
	"needs_tool/typescript": {"%s code checks need Node.js with npm\nBiv doesn't install Node.js for you",
		"%s 코드 검사에는 Node.js와 npm이 필요해요\nBiv가 대신 설치하지는 않아요"},
	"needs_tool/python": {"%s code checks need Biv's Python (not ready yet)",
		"%s 코드 검사에는 Biv의 Python이 필요해요\n아직 준비되지 않았어요"},
	"not_managed/rust": {"%s code checks come with rustup\nBiv doesn't install them for you",
		"%s 코드 검사는 rustup과 함께 설치돼요\nBiv가 대신 설치하지는 않아요"},
	"not_managed": {"%s code checks come with Apple Command Line Tools\nBiv doesn't install them for you",
		"%s 코드 검사는 Apple Command Line Tools와 함께 설치돼요\nBiv가 대신 설치하지는 않아요"},
}

func setupCodeChecks(env setupEnv) error {
	if env.signInOnly {
		return nil
	}
	languages := codeChecksLanguages()
	if len(languages) == 0 {
		env.report.set("code-checks", "not_needed", "")
		return nil
	}
	states := make(map[string]string, len(languages))
	var asked []string
	for _, language := range languages {
		if language == "python" && env.report.Components["python"].State != "ready" {
			states[language] = "needs_tool"
		} else {
			asked = append(asked, language)
		}
	}
	if len(asked) > 0 {
		checked, err := activation.SetupCodeChecks(env.ctx, env.reg, asked, false)
		if err != nil {
			env.report.set("code-checks", "unchecked", "")
			env.report.Details["code_checks"] = err.Error()
			return nil
		}
		var missing []string
		for _, language := range asked {
			if states[language] = checked[language]; checked[language] == "missing" {
				missing = append(missing, language)
			}
		}
		fetch, err := codeChecksBefore(env, missing, states)
		if err != nil {
			return err
		}
		if len(fetch) > 0 {
			installed, err := activation.SetupCodeChecks(env.ctx, env.reg, fetch, true)
			if err != nil {
				env.report.Details["code_checks_error"] = err.Error()
			}
			for _, language := range fetch {
				if states[language] = installed[language]; installed[language] == "" {
					states[language] = "failed"
				}
			}
		}
	}
	state, summary := "ready", make([]string, 0, len(languages))
	for _, language := range languages {
		switch states[language] {
		case "failed":
			state = "unavailable"
		case "needs_tool", "not_managed":
			if state == "ready" {
				state = "unsupported"
			}
		}
		summary = append(summary, language+"="+states[language])
		if states[language] != "ready" {
			if err := codeChecksSay(env, states[language], language); err != nil {
				return err
			}
		}
	}
	env.report.set("code-checks", state, "")
	env.report.Details["code_checks"] = strings.Join(summary, " ")
	return nil
}

func codeChecksBefore(env setupEnv, missing []string, states map[string]string) ([]string, error) {
	var fetch []string
	for _, language := range missing {
		line := codeChecksLine(env.talk.lang, "before", language)
		if language == "python" {
			python, err := activation.SetupPython(env.ctx, env.reg, false)
			switch {
			case err != nil:
				states[language] = "failed"
				env.report.Details["code_checks_python"] = "unread"
				continue
			case python["source"] == "biv":
				env.report.Details["code_checks_python"] = "checker"
			default:
				env.report.Details["code_checks_python"] = "checker_and_python"
				line = codeChecksPythonLine(env.talk.lang, python)
			}
		}
		if err := talkTellText(env.talk, setupSaysStarting, line); err != nil {
			return nil, err
		}
		fetch = append(fetch, language)
	}
	return fetch, nil
}

func codeChecksPythonLine(lang string, python map[string]string) string {
	version, size := pythonMajorMinor(python["version"]), python["megabytes"]
	if lang == "ko" {
		return fmt.Sprintf("Python 코드 검사 도구와 Python %s(약 %s MB)를 받는 중이에요…", version, size)
	}
	return fmt.Sprintf("Downloading Python code checker & Python %s (~%s MB)…", version, size)
}

func codeChecksSay(env setupEnv, state, language string) error {
	if _, ok := codeChecksWords[state+"/"+language]; !ok && codeChecksWords[state][0] == "" {
		return nil
	}
	mark := setupSaysNote
	if state == "installed" {
		mark = setupSaysDone
	}
	return talkTellText(env.talk, mark, codeChecksLine(env.talk.lang, state, language))
}

func codeChecksLine(lang, state, language string) string {
	words, ok := codeChecksWords[state+"/"+language]
	if !ok {
		words = codeChecksWords[state]
	}
	i := 0
	if lang == "ko" {
		i = 1
	}
	return fmt.Sprintf(words[i], codeChecksNames[language][i])
}

func codeChecksLanguages() []string {
	dir, err := os.Getwd()
	if err != nil || codeChecksSameFolder(dir, "/") {
		return nil
	}
	if home, err := os.UserHomeDir(); err != nil || codeChecksSameFolder(dir, home) {
		return nil
	}
	var languages []string
	for _, marker := range codeChecksMarkers {
		for _, file := range marker.files {
			if info, err := os.Lstat(filepath.Join(dir, file)); err == nil && info.Mode().IsRegular() {
				languages = append(languages, marker.language)
				break
			}
		}
	}
	return languages
}

func codeChecksSameFolder(a, b string) bool {
	x, err := os.Stat(a)
	if err != nil {
		return false
	}
	y, err := os.Stat(b)
	return err == nil && os.SameFile(x, y)
}
