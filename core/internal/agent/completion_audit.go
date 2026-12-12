package agent

import (
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/runstate"
)

type AuditFinding struct {
	Kind   string         `json:"kind"`
	Claim  string         `json:"claim,omitempty"`
	File   string         `json:"file,omitempty"`
	Line   int            `json:"line,omitempty"`
	Text   string         `json:"text"`
	Reason string         `json:"reason"`
	RunID  runstate.RunID `json:"run_id,omitempty"`
}

const (
	maxAuditText = 200
)

var markerPatterns = []struct {
	kind, reason string
	pattern      *regexp.Regexp
}{
	{"placeholder", "adds a TODO, FIXME or XXX marker", regexp.MustCompile(`\b(?:TODO|FIXME|XXX)\b`)},
	{"placeholder", "adds a not-implemented placeholder", regexp.MustCompile(`(?i:\bnot implemented\b)|\bunimplemented\b|\bNotImplementedError\b`)},
	{"skipped_test", "skips or focuses a test", regexp.MustCompile(`\bt\.Skip(?:Now|f)?\(|@pytest\.mark\.(?:skip|skipif|xfail)\b|\b(?:it|describe|test)\.(?:skip|only|todo)\(|\b(?:xit|xdescribe|xtest)\(|\.only\(`)},
}

func CommandKinds(argv []string) map[string]bool {
	kinds := map[string]bool{}
	if len(argv) == 0 {
		return kinds
	}
	if shell := path.Base(argv[0]); (shell == "sh" || shell == "bash" || shell == "zsh") && len(argv) >= 3 &&
		strings.HasPrefix(argv[1], "-") && strings.HasSuffix(argv[1], "c") {
		if strings.Contains(argv[2], "||") {
			return kinds
		}
		for _, segment := range shellSeparator.Split(argv[2], -1) {
			classifyCommand(strings.Fields(segment), kinds)
		}
		return kinds
	}
	classifyCommand(argv, kinds)
	return kinds
}

var (
	shellSeparator = regexp.MustCompile(`&&|;|\||\n`)
	envAssignment  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
)

func classifyCommand(tokens []string, kinds map[string]bool) {
	for len(tokens) > 0 && (envAssignment.MatchString(tokens[0]) || slices.Contains([]string{"env", "time", "command", "exec", "nice"}, tokens[0])) {
		tokens = tokens[1:]
	}
	if len(tokens) == 0 {
		return
	}
	program, args := path.Base(tokens[0]), tokens[1:]
	first := ""
	if len(args) > 0 {
		first = args[0]
	}
	has := func(names ...string) bool {
		return slices.ContainsFunc(args, func(arg string) bool { return slices.Contains(names, arg) })
	}
	switch program {
	case "go":
		switch first {
		case "test":
			kinds["test"] = true
		case "build", "install":
			kinds["build"] = true
		case "vet":
			kinds["lint"] = true
		}
	case "npm", "pnpm", "yarn", "bun":
		if first == "exec" || first == "dlx" || first == "x" {
			classifyCommand(args[1:], kinds)
			return
		}
		script := first
		if (first == "run" || first == "run-script") && len(args) > 1 {
			script = args[1]
		}
		name, _, _ := strings.Cut(script, ":")
		switch name {
		case "test", "t", "vitest", "jest":
			kinds["test"] = true
		case "build":
			kinds["build"] = true
		case "lint":
			kinds["lint"] = true
		case "typecheck", "type-check", "check-types", "tsc":
			kinds["typecheck"] = true
		}
	case "npx", "bunx":
		classifyCommand(args, kinds)
	case "pytest", "py.test", "jest", "vitest", "mocha", "rspec", "phpunit", "ctest":
		kinds["test"] = true
	case "python", "python3":
		if len(args) > 1 && first == "-m" {
			switch args[1] {
			case "pytest", "unittest":
				kinds["test"] = true
			case "mypy", "pyright":
				kinds["typecheck"] = true
			case "ruff", "flake8", "pylint":
				kinds["lint"] = true
			}
		}
	case "cargo":
		switch first {
		case "test", "nextest":
			kinds["test"] = true
		case "build", "check":
			kinds["build"] = true
		case "clippy":
			kinds["lint"] = true
		}
	case "make", "gmake":
		target := ""
		for _, arg := range args {
			if !strings.HasPrefix(arg, "-") && !strings.Contains(arg, "=") {
				target = arg
				break
			}
		}
		switch {
		case strings.Contains(target, "test") || strings.Contains(target, "check"):
			kinds["test"] = true
		case strings.Contains(target, "lint"):
			kinds["lint"] = true
		case target == "" || target == "all" || strings.Contains(target, "build"):
			kinds["build"] = true
		}
	case "tsc", "vue-tsc", "mypy", "pyright":
		kinds["typecheck"] = true
	case "eslint", "golangci-lint", "staticcheck", "ruff", "flake8", "pylint", "rubocop", "shellcheck", "swiftlint", "ktlint", "biome":
		kinds["lint"] = true
	case "swift", "dotnet":
		switch first {
		case "test":
			kinds["test"] = true
		case "build":
			kinds["build"] = true
		}
	case "xcodebuild":
		if has("test") {
			kinds["test"] = true
		} else {
			kinds["build"] = true
		}
	case "gradle", "gradlew", "mvn", "mvnw":
		if has("test", "check", "verify") {
			kinds["test"] = true
		}
		if has("build", "assemble", "package", "compile", "install") {
			kinds["build"] = true
		}
	case "deno":
		switch first {
		case "test":
			kinds["test"] = true
		case "check":
			kinds["typecheck"] = true
		case "lint":
			kinds["lint"] = true
		}
	}
}

func auditMarkers(file, current string, added map[string]int) []AuditFinding {
	var findings []AuditFinding
	for index, line := range strings.Split(current, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if added[line] == 0 {
			continue
		}
		added[line]--
		for _, marker := range markerPatterns {
			if marker.pattern.MatchString(line) {
				findings = append(findings, AuditFinding{Kind: marker.kind, File: file, Line: index + 1,
					Text: clip(strings.TrimSpace(line)), Reason: marker.reason})
				break
			}
		}
	}
	return findings
}

func lineCounts(text string) map[string]int {
	counts := map[string]int{}
	if text == "" {
		return counts
	}
	for _, line := range strings.Split(text, "\n") {
		counts[strings.TrimSuffix(line, "\r")]++
	}
	return counts
}

func addLines(into map[string]int, after string, before map[string]int) {
	for line, count := range lineCounts(after) {
		into[line] += max(0, count-before[line])
	}
}

func MarkerLines(text string) map[string]int {
	lines := map[string]int{}
	for line, count := range lineCounts(text) {
		for _, marker := range markerPatterns {
			if marker.pattern.MatchString(line) {
				lines[line] = count
				break
			}
		}
	}
	return lines
}

func clip(text string) string {
	if len(text) <= maxAuditText {
		return text
	}
	end := maxAuditText
	for end > 0 && !utf8.ValidString(text[:end]) {
		end--
	}
	return text[:end] + "..."
}
