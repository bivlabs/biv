package tools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var ErrBlocked = errors.New("blocked command")

type commandGuard struct {
	home, workspace string
	secrets         []string
}

func (e Executor) guard() commandGuard {
	home, _ := os.UserHomeDir()
	return commandGuard{home: home, workspace: e.Workspace, secrets: e.Secrets}
}

func (e Executor) blocked(argv []string) error {
	return e.guard().check(argv)
}

func (e Executor) blockedInput(argv []string, text string) error {
	if !shellInput(argv) {
		return nil
	}
	return refusal(e.guard().script(text))
}

func (g commandGuard) check(argv []string) error {
	return refusal(g.command(argv))
}

func refusal(rule string) error {
	if rule == "" {
		return nil
	}
	return fmt.Errorf("%w: %s. This needs the owner; do not try another way.", ErrBlocked, rule)
}

var systemDirectories = map[string]bool{"system": true, "library": true, "applications": true, "users": true,
	"usr": true, "bin": true, "sbin": true, "etc": true, "var": true, "private": true, "opt": true}

var commandPrefixes = map[string]string{"env": "uPS", "command": "", "exec": "a", "nohup": "", "time": "",
	"nice": "n", "xargs": "EIJLnPRSsd"}

var assignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

func (g commandGuard) command(argv []string) string {
	words := make([]string, len(argv))
	for i, word := range argv {
		words[i] = g.expand(word)
		if strings.Contains(word, "master.key") || g.secret(words[i]) {
			return "engine credentials"
		}
	}
	words = commandStart(words)
	if len(words) == 0 {
		return ""
	}
	name, args := filepath.Base(words[0]), words[1:]
	switch {
	case name == "biv-core" && len(args) >= 2 && slices.Equal(args[len(args)-2:], []string{"computer", "resume"}):
		return "only the owner may resume computer control"
	case name == "sh" || name == "bash" || name == "zsh" || name == "dash" || name == "ksh":
		if script, ok := shellScript(args); ok {
			return g.script(script)
		}
	case name == "sudo" || name == "su" || name == "doas":
		return "privilege change (" + name + ")"
	case name == "rm" && recursive(args):
		return g.deletes(operands(args))
	case name == "find" && slices.Contains(args, "-delete"):
		return g.deletes(findRoots(args))
	case name == "diskutil" && slices.ContainsFunc(args, diskEraseVerb),
		strings.HasPrefix(name, "mkfs"), strings.HasPrefix(name, "newfs"),
		name == "dd" && slices.ContainsFunc(args, func(arg string) bool {
			return strings.HasPrefix(arg, "of=/dev/disk") || strings.HasPrefix(arg, "of=/dev/rdisk")
		}):
		return "disk erase or format"
	case name == "security":
		return keychainRule(args)
	case name == "git" && forcePush(args):
		return "force push"
	case name == "shutdown" || name == "reboot" || name == "halt" ||
		name == "launchctl" && len(args) > 0 && args[0] == "reboot":
		return "shutdown or reboot"
	}
	return ""
}

func (g commandGuard) script(text string) string {
	commands, nested := splitShell(text)
	for _, inner := range nested {
		if rule := g.script(inner); rule != "" {
			return rule
		}
	}
	for _, words := range commands {
		if rule := g.command(words); rule != "" {
			return rule
		}
	}
	return ""
}

func (g commandGuard) expand(word string) string {
	if g.home == "" {
		return word
	}
	if word == "~" || strings.HasPrefix(word, "~/") {
		word = g.home + word[1:]
	}
	return strings.NewReplacer("${HOME}", g.home, "$HOME", g.home).Replace(word)
}

func (g commandGuard) resolve(word string) string {
	if !filepath.IsAbs(word) {
		word = filepath.Join(g.workspace, word)
	}
	return filepath.Clean(word)
}

func (g commandGuard) deletes(targets []string) string {
	home := strings.ToLower(filepath.Clean(g.home))
	for _, target := range targets {
		path := g.resolve(target)
		lower := strings.ToLower(path)
		dir, base := filepath.Dir(lower), filepath.Base(lower)
		if lower == "/" || g.home != "" && (lower == home || dir == home) ||
			dir == "/" && (systemDirectories[base] || strings.ContainsAny(base, "*?[")) {
			return "recursive delete of " + path
		}
	}
	return ""
}

func (g commandGuard) secret(word string) bool {
	return slices.ContainsFunc(g.secrets, func(directory string) bool {
		return directory != "" && (strings.Contains(word, directory) || within(g.resolve(word), directory))
	})
}

var shells = map[string]bool{"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "fish": true}

func shellInput(argv []string) bool {
	words := commandStart(argv)
	if len(words) == 0 || !shells[filepath.Base(words[0])] {
		return false
	}
	for i := 1; i < len(words); i++ {
		arg := words[i]
		switch {
		case arg == "--":
			return i+1 == len(words)
		case !strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "+"):
			return false
		case arg == "-o" || arg == "+o" || arg == "-O" || arg == "+O":
			i++
		case strings.HasPrefix(arg, "--"):
		case strings.ContainsRune(arg, 's'):
			return true
		}
	}
	return true
}

func within(path, directory string) bool {
	return path == directory || strings.HasPrefix(path, directory+string(filepath.Separator))
}

func commandStart(words []string) []string {
	for len(words) > 0 {
		word := words[0]
		valued, prefix := commandPrefixes[filepath.Base(word)]
		switch {
		case assignment.MatchString(word) || slices.Contains([]string{"{", "}", "!", "if", "then", "else", "elif", "do", "while", "until"}, word):
			words = words[1:]
		case prefix:
			words = words[1:]
			for len(words) > 0 && (strings.HasPrefix(words[0], "-") || word == "env" && strings.Contains(words[0], "=")) {
				option := words[0]
				words = words[1:]
				if option == "--" {
					break
				}
				if len(option) == 2 && strings.ContainsRune(valued, rune(option[1])) && len(words) > 0 {
					words = words[1:]
				}
			}
		default:
			return words
		}
	}
	return words
}

func shellScript(args []string) (string, bool) {
	command := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case !strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "+"):
			return arg, command
		case arg == "-o" || arg == "+o":
			i++
		case !strings.HasPrefix(arg, "--") && strings.Contains(arg, "c"):
			command = true
		}
	}
	return "", false
}

func shortFlag(arg string) bool { return strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") }

func recursive(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		if arg == "--recursive" || shortFlag(arg) && strings.ContainsAny(arg, "rR") {
			return true
		}
	}
	return false
}

func operands(args []string) []string {
	var result []string
	for i, arg := range args {
		if arg == "--" {
			return append(result, args[i+1:]...)
		}
		if !strings.HasPrefix(arg, "-") {
			result = append(result, arg)
		}
	}
	return result
}

func findRoots(args []string) []string {
	i := 0
	for i < len(args) && shortFlag(args[i]) && len(args[i]) == 2 {
		i++
	}
	var roots []string
	for ; i < len(args) && !strings.HasPrefix(args[i], "-") && args[i] != "(" && args[i] != "!"; i++ {
		roots = append(roots, args[i])
	}
	if len(roots) == 0 {
		roots = []string{"."}
	}
	return roots
}

func diskEraseVerb(arg string) bool {
	verb := strings.ToLower(arg)
	return strings.HasPrefix(verb, "erase") || slices.Contains([]string{"partitiondisk", "zerodisk", "secureerase", "reformat"}, verb)
}

func keychainRule(args []string) string {
	i := 0
	for i < len(args) && strings.HasPrefix(args[i], "-") {
		i++
	}
	if i == len(args) {
		return ""
	}
	verb := args[i]
	switch {
	case verb == "delete-generic-password" || verb == "delete-internet-password" || verb == "delete-keychain":
		return "keychain deletion"
	case strings.HasPrefix(verb, "find-") && strings.HasSuffix(verb, "-password") &&
		slices.ContainsFunc(args[i+1:], func(arg string) bool { return shortFlag(arg) && strings.ContainsAny(arg, "wg") }):
		return "keychain secret read"
	}
	return ""
}

func forcePush(args []string) bool {
	_, sub, rest := gitArgs(args)
	if sub != "push" {
		return false
	}
	return slices.ContainsFunc(rest, func(arg string) bool {
		return arg == "--force" || strings.HasPrefix(arg, "--force-with-lease") ||
			shortFlag(arg) && strings.Contains(arg, "f") || strings.HasPrefix(arg, "+")
	})
}

var gitValued = map[string]bool{"-C": true, "-c": true, "--git-dir": true, "--work-tree": true, "--namespace": true,
	"--config-env": true, "--super-prefix": true}

func gitArgs(args []string) (globals []string, sub string, rest []string) {
	i := 0
	for ; i < len(args) && strings.HasPrefix(args[i], "-"); i++ {
		if gitValued[args[i]] && i+1 < len(args) {
			i++
		}
	}
	if i >= len(args) {
		return args, "", nil
	}
	return args[:i], args[i], args[i+1:]
}

func splitShell(text string) (commands [][]string, nested []string) {
	pieces, inner := shellPieces(text)
	for _, piece := range pieces {
		commands = append(commands, piece.words)
	}
	return commands, inner
}

type shellPiece struct {
	words []string
	piped bool
}

func shellPieces(text string) (pieces []shellPiece, nested []string) {
	var words []string
	var word strings.Builder
	inWord := false
	endWord := func() {
		if inWord {
			words = append(words, word.String())
			word.Reset()
			inWord = false
		}
	}
	endCommand := func(piped bool) {
		endWord()
		if len(words) > 0 {
			pieces = append(pieces, shellPiece{words: words, piped: piped})
			words = nil
		}
	}
	var quote byte
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case quote == '\'':
			if c == '\'' {
				quote = 0
			} else {
				word.WriteByte(c)
			}
		case c == '\\' && i+1 < len(text):
			i++
			word.WriteByte(text[i])
			inWord = true
		case c == '$' && i+1 < len(text) && text[i+1] == '(':
			end := closingParen(text, i+2)
			nested = append(nested, text[i+2:end])
			i, inWord = end, true
		case c == '`':
			end := strings.IndexByte(text[i+1:], '`')
			if end < 0 {
				end = len(text) - i - 1
			}
			nested = append(nested, text[i+1:i+1+end])
			i, inWord = i+1+end, true
		case quote == '"':
			if c == '"' {
				quote = 0
			} else {
				word.WriteByte(c)
			}
		case c == '\'' || c == '"':
			quote, inWord = c, true
		case c == ' ' || c == '\t':
			endWord()
		case c == '&' && i > 0 && (text[i-1] == '>' || text[i-1] == '<'):
			word.WriteByte(c)
			inWord = true
		case strings.IndexByte(";&|\n()", c) >= 0:
			endCommand(c == '|' && (i+1 == len(text) || text[i+1] != '|') && (i == 0 || text[i-1] != '|'))
		default:
			word.WriteByte(c)
			inWord = true
		}
	}
	endCommand(false)
	return pieces, nested
}

func closingParen(text string, start int) int {
	depth := 1
	for i := start; i < len(text); i++ {
		switch text[i] {
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return len(text)
}
