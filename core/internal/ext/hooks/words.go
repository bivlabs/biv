package hooks

import (
	"errors"
	"strings"
)

func quoteWord(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_./:@%+,-") == "" {
		switch s {
		case "if", "then", "elif", "else", "fi", "for", "while", "until", "do", "done", "case", "esac", "in", "time", "function", "select", "coproc":
		default:
			return s
		}
	}
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func splitCommand(s string) ([]string, error) { return shellWords(s, false) }

func ReferenceWords(s string) ([]string, error) { return shellWords(s, true) }

func shellWords(s string, references bool) ([]string, error) {
	var words []string
	var word strings.Builder
	var quote byte
	active := false
	flush := func() {
		if active {
			words = append(words, word.String())
			word.Reset()
			active = false
		}
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == 0:
			return nil, errors.New("NUL in command")
		case quote != 0 && c == quote:
			quote = 0
		case quote == '\'':
			word.WriteByte(c)
		case c == '\\':
			i++
			if i >= len(s) || s[i] == 0 {
				return nil, errors.New("invalid command escape")
			}
			if s[i] == '\n' {
				continue
			}
			if quote == '"' && !strings.ContainsRune(`"$`+"`"+`\\`, rune(s[i])) {
				word.WriteByte('\\')
			}
			word.WriteByte(s[i])
			active = true
		case c == '$' || c == '`':
			return nil, errors.New("shell expansion cannot be mapped to argv")
		case quote == '"':
			word.WriteByte(c)
		case c == '\'' || c == '"':
			quote = c
			active = true
		case c == ' ' || c == '\t':
			flush()
		case references && strings.ContainsRune("\n\r|&;<>()", rune(c)):
			flush()
		case strings.ContainsRune("\n\r|&;<>()*?[]~#{}", rune(c)):
			return nil, errors.New("shell syntax cannot be mapped to argv")
		default:
			word.WriteByte(c)
			active = true
		}
	}
	if quote != 0 {
		return nil, errors.New("unterminated command quote")
	}
	flush()
	if len(words) == 0 || words[0] == "" {
		return nil, errors.New("empty command")
	}
	return words, nil
}
