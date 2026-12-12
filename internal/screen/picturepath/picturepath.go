package picturepath

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

var kinds = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true,
	".heic": false, ".heif": false, ".avif": false, ".tif": false, ".tiff": false, ".bmp": false, ".svg": false,
}

func Paths(paste string) []string {
	words, ok := split(strings.TrimSpace(paste))
	if !ok || len(words) == 0 {
		return nil
	}
	paths := make([]string, 0, len(words))
	for _, word := range words {
		path := resolve(word)
		if _, picture := kinds[strings.ToLower(filepath.Ext(path))]; path == "" || !picture {
			return nil
		}
		paths = append(paths, path)
	}
	return paths
}

func Taken(path string) bool {
	return kinds[strings.ToLower(filepath.Ext(path))]
}

func resolve(word string) string {
	switch {
	case strings.HasPrefix(word, "file://"):
		u, err := url.Parse(word)
		if err != nil || u.Host != "" && u.Host != "localhost" || u.RawQuery != "" || u.Fragment != "" || !filepath.IsAbs(u.Path) {
			return ""
		}
		return u.Path
	case strings.HasPrefix(word, "~/"):
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		return filepath.Join(home, word[2:])
	case filepath.IsAbs(word):
		return word
	}
	return ""
}

func split(s string) ([]string, bool) {
	var words []string
	var word strings.Builder
	var quote rune
	inWord := false
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case quote == '\'':
			if r == '\'' {
				quote = 0
			} else {
				word.WriteRune(r)
			}
		case quote == '"':
			switch {
			case r == '"':
				quote = 0
			case r == '\\' && i+1 < len(rs) && (rs[i+1] == '"' || rs[i+1] == '\\'):
				i++
				word.WriteRune(rs[i])
			default:
				word.WriteRune(r)
			}
		case r == '\\':
			if i+1 == len(rs) {
				return nil, false
			}
			i++
			word.WriteRune(rs[i])
			inWord = true
		case r == '\'' || r == '"':
			quote, inWord = r, true
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			if inWord {
				words = append(words, word.String())
				word.Reset()
				inWord = false
			}
		default:
			word.WriteRune(r)
			inWord = true
		}
	}
	if quote != 0 {
		return nil, false
	}
	if inWord {
		words = append(words, word.String())
	}
	return words, true
}
