package cli_test

import (
	"bytes"
	"io"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/cli"
)

func TestBashCompletionUsesCommandPositionWithoutExecutingBiv(t *testing.T) {
	var script bytes.Buffer
	if err := cli.Run(bounded(t), []string{"completion", "bash"}, cli.Streams{Out: &script, Err: io.Discard}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		words []string
		want  []string
	}{
		{"root", []string{"biv", "con"}, []string{"config"}},
		{"restore", []string{"biv", "rest"}, []string{"restore"}},
		{"modes", []string{"biv", "auth", "l"}, []string{"login", "logout"}},
		{"models", []string{"biv", "models", ""}, []string{"slots", "default"}},
		{"models set", []string{"biv", "models", "slots", ""}, []string{"set"}},
		{"socket", []string{"biv", "--core-socket", "/a path/socket", "skills", "l"}, []string{"list"}},
		{"equal", []string{"biv", "--core-socket=/a path/socket", "completion", "z"}, []string{"zsh"}},
		{"value", []string{"biv", "--core-socket", ""}, nil},
		{"free argument", []string{"biv", "status", "con"}, nil},
		{"stop flags", []string{"biv", "--", "config", ""}, []string{"show"}},
		{"unknown flag", []string{"biv", "--unknown", ""}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var input strings.Builder
			input.Write(script.Bytes())
			input.WriteString("\nCOMP_WORDS=(")
			for _, word := range tc.words {
				input.WriteString("'" + strings.ReplaceAll(word, "'", "'\\''") + "' ")
			}
			input.WriteString(")\nCOMP_CWORD=$((${#COMP_WORDS[@]}-1))\n_biv_complete\n")
			input.WriteString("for word in \"${COMPREPLY[@]}\"; do printf '%s\\n' \"$word\"; done\n")
			cmd := exec.CommandContext(bounded(t), "/bin/bash", "--noprofile", "--norc")
			cmd.Env = []string{"PATH=" + t.TempDir(), "HOME=" + t.TempDir()}
			cmd.Stdin = strings.NewReader(input.String())
			output, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("completion: %v: %s", err, output)
			}
			got := strings.Fields(string(output))
			if len(got) == 0 {
				got = nil
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("completion %v = %v, want %v", tc.words, got, tc.want)
			}
		})
	}
}
