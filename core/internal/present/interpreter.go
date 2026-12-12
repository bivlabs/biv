package present

import (
	"path"
	"strings"
)

var interpreterNames = map[string]string{"python": "Python", "node": "Node.js", "ruby": "Ruby", "perl": "Perl", "php": "PHP"}

func interpreterLabel(name string) string {
	family := strings.TrimRight(name, "0123456789.")
	shown, ok := interpreterNames[family]
	switch {
	case !ok:
		return name
	case family == name:
		return shown
	}
	return shown + " " + name[len(family):]
}

func interpreterFile(argv []string) string {
	for _, arg := range argv[min(1, len(argv)):] {
		switch {
		case arg == "-m" || arg == "-c" || arg == "-e" || arg == "--eval" || arg == "-p" || arg == "--print" || arg == "-":
			return ""
		case !strings.HasPrefix(arg, "-") && strings.LastIndexByte(path.Base(arg), '.') > 0:
			return arg
		}
	}
	return ""
}
