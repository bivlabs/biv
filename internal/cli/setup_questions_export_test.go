package cli

import (
	"bufio"
	"context"
	"io"
	"net"

	"github.com/bivlabs/biv/internal/client"
)

func SetupAccountQuestions(ctx context.Context, socket, token, lang string, in io.Reader, out io.Writer) (chatgpt, claude string) {
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", socket)
	}
	manage := client.NewManagementWithCapability(dial, func(context.Context) (string, error) { return token, nil })
	c := command{io: Streams{In: in, Out: out}}
	answers := bufio.NewReader(in)
	talk := &setupTalk{out: out, lang: lang}
	return c.setupChatGPT(ctx, manage, talk, true, answers), c.setupClaudeCode(ctx, manage, talk, true, answers)
}

func SetupAccountWords(lang string) (chatgpt, page, terms, claude string) {
	return setupSay(lang, setupChatGPTSignIn), setupSay(lang, setupSignInPage), setupSay(lang, setupClaudeCodeTerms), setupSay(lang, setupClaudeCodeSignIn)
}
