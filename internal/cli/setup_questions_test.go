package cli

import (
	"bufio"
	"bytes"
	"strings"
	"testing"
)

func TestSetupQuestionDefaults(t *testing.T) {
	for _, tc := range []struct {
		name  string
		line  setupLine
		enter setupEnter
	}{
		{"chatgpt sign-in", setupChatGPTSignIn, setupEnterYes},
		{"claude code terms", setupClaudeCodeTerms, setupEnterNo},
		{"claude code sign-in", setupClaudeCodeSignIn, setupEnterYes},
		{"undo tools", setupUndoTools, setupEnterNo},
		{"page opened", setupSignInOpened, setupSays},
		{"page to open", setupSignInPage, setupSays},
	} {
		if tc.line.enter != tc.enter {
			t.Errorf("%s: Enter answers %d, want %d", tc.name, tc.line.enter, tc.enter)
		}
		if tc.line.en == "" || tc.line.ko == "" || tc.line.en == tc.line.ko {
			t.Errorf("%s: no line in both languages", tc.name)
		}
	}
}

func TestSetupAskReadsAnswersInEitherLanguage(t *testing.T) {
	questions := []setupLine{setupChatGPTSignIn, setupClaudeCodeTerms, setupClaudeCodeSignIn, setupUndoTools}
	for _, lang := range []string{"en", "ko"} {
		for _, question := range questions {
			for _, tc := range []struct {
				input string
				want  bool
			}{
				{"\n", question.enter == setupEnterYes}, {"  \n", question.enter == setupEnterYes},
				{"y\n", true}, {"Y\n", true}, {"yes\n", true}, {" YES \n", true},
				{"n\n", false}, {"no\n", false}, {"later\n", false}, {"", false},
			} {
				var out bytes.Buffer
				got := setupAsk(&out, bufio.NewReader(strings.NewReader(tc.input)), lang, question)
				said := setupSay(lang, question)
				if tc.input == "" {
					said += "\n"
				}
				if got != tc.want || out.String() != said {
					t.Errorf("%s %q to %q: answered %t, said %q", lang, tc.input, question.en, got, out.String())
				}
			}
		}
	}
	if setupSay("ko", setupChatGPTSignIn) != setupChatGPTSignIn.ko || setupSay("en", setupChatGPTSignIn) != setupChatGPTSignIn.en ||
		setupSay("", setupChatGPTSignIn) != setupChatGPTSignIn.en {
		t.Error("the display language does not pick the line")
	}
}
