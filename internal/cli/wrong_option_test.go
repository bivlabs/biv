package cli

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestAWrongOptionIsSaidOnceWithItsHelpTopic(t *testing.T) {
	directory := t.TempDir()
	t.Setenv("HOME", directory)
	t.Setenv("XDG_CONFIG_HOME", directory)
	for _, tc := range []struct {
		args          []string
		topic, option string
	}{
		{[]string{"--nope"}, "", "--nope"},
		{[]string{"status", "--nope"}, "status", "--nope"},
		{[]string{"run", "-x"}, "run", "-x"},
		{[]string{"goal", "list", "--nope"}, "goal", "--nope"},
		{[]string{"skills", "list", "--nope"}, "skills", "--nope"},
		{[]string{"auth", "logout", "--nope"}, "auth", "--nope"},
	} {
		var stderr bytes.Buffer
		err := Run(t.Context(), tc.args, Streams{In: strings.NewReader(""), Out: io.Discard, Err: &stderr})
		var oe *optionError
		if !errors.As(err, &oe) || oe.topic != tc.topic || oe.option != tc.option || oe.problem != "unknown" {
			t.Errorf("%v: got %v", tc.args, err)
		}
		if stderr.Len() != 0 {
			t.Errorf("%v: printed besides the error: %q", tc.args, stderr.String())
		}
	}
	var stderr bytes.Buffer
	if err := Run(t.Context(), []string{"status", "-h"}, Streams{In: strings.NewReader(""), Out: io.Discard, Err: &stderr}); err != nil || stderr.Len() == 0 {
		t.Fatalf("status -h no longer lists its options: %v %q", err, stderr.String())
	}
}
