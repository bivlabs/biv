package cli_test

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/cli"
)

func TestSetupMissingClaudeCodeReportsInstallURL(t *testing.T) {
	h := newSetupHome(t)
	socket := filepath.Join(h.data, "core.sock")
	engine := serveSetupEngine(t, socket, "missing")
	for _, lang := range []string{"en", "ko"} {
		var out bytes.Buffer
		_, state := cli.SetupAccountQuestions(bounded(t), socket, "fixture-manage", lang, strings.NewReader("n\n"), &out)
		_, posts, _ := engine.seen()
		if state != "unavailable" || len(posts) != 0 || !strings.Contains(out.String(), "https://example.com/install") {
			t.Fatalf("%s: state=%s posts=%v output=%q", lang, state, posts, out.String())
		}
	}
}

func TestSetupAsksForAccountsInTheDisplayLanguage(t *testing.T) {
	for _, lang := range []string{"en", "ko"} {
		t.Run(lang, func(t *testing.T) {
			h := newSetupHome(t)
			socket := filepath.Join(h.data, "core.sock")
			engine := serveSetupEngine(t, socket, "off")
			var out bytes.Buffer
			chatgpt, claude := cli.SetupAccountQuestions(bounded(t), socket, "fixture-manage", lang, strings.NewReader("\ny\nn\n"), &out)
			if chatgpt != "ready" || claude != "missing" {
				t.Fatalf("chatgpt %s, claude %s", chatgpt, claude)
			}
			_, posts, refused := engine.seen()
			if len(posts) != 2 || !strings.HasPrefix(posts[0], "POST /v1/auth/logins ") ||
				posts[1] != `POST /v1/auth/claude-code {"enabled":true,"accept_terms":true}` || len(refused) != 0 {
				t.Fatalf("posts %v, refused %v", posts, refused)
			}
			ask, page, terms, signIn := cli.SetupAccountWords(lang)
			want := ask + page + " https://auth.example/authorize\n" +
				"Claude runs only through your own Claude Code.\nhttps://example.com/terms\n" + terms + signIn
			if out.String() != want {
				t.Fatalf("said %q, want %q", out.String(), want)
			}
		})
	}
}
