package cli

import (
	"context"
	"strings"
	"time"

	"github.com/bivlabs/biv/internal/oscommand"
)

const talkLanguage = "BIV_INSTALL_LANG"

func setupLanguage(ctx context.Context, system string, run oscommand.Runner, getenv func(string) string) string {
	first := getenv(talkLanguage)
	if first == "" && system == "darwin" {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if data, err := run(ctx, "/usr/bin/defaults", "read", "-g", "AppleLanguages"); err == nil {
			value := strings.TrimSpace(string(data))
			if strings.HasPrefix(value, "(") && strings.HasSuffix(value, ")") {
				head, _, _ := strings.Cut(value[1:len(value)-1], ",")
				first = strings.Trim(strings.TrimSpace(head), `"`)
			}
		}
	}
	if first == "" {
		first = getenv("LC_ALL")
		if first == "" {
			first = getenv("LANG")
		}
	}
	if strings.HasPrefix(strings.ToLower(first), "ko") {
		return "ko"
	}
	return "en"
}
