package plainwords

import (
	"strings"
	"unicode/utf8"
)

func inflect(equivalent, tail string) (string, int) {
	r, _ := utf8.DecodeLastRuneInString(equivalent)
	if r < '가' || r > '힣' {
		return "", 0
	}
	final := (r - '가') % 28
	for _, pair := range [][2]string{{"으로", "로"}, {"이나", "나"}, {"이랑", "랑"}, {"은", "는"}, {"이", "가"}, {"을", "를"}, {"과", "와"}} {
		for _, original := range pair {
			if !strings.HasPrefix(tail, original) {
				continue
			}
			if final == 0 || pair[0] == "으로" && final == 8 {
				return pair[1], len(original)
			}
			return pair[0], len(original)
		}
	}
	return "", 0
}
