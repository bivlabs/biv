package signin

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

func TestAProgramRunsByItsPathWithItsEnvironment(t *testing.T) {
	for _, argv := range [][]string{nil, {"env"}, {"bin/env"}} {
		if _, err := New(argv, nil); err == nil {
			t.Errorf("%q was prepared", argv)
		}
	}
	p, err := New([]string{"/usr/bin/env"}, map[string]string{"SIGNIN_TEST_B": "2", "SIGNIN_TEST_A": "1"})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	p.SetStdin(strings.NewReader(""))
	p.SetStdout(&out)
	p.SetStderr(io.Discard)
	if err := p.Run(); err != nil {
		t.Fatal(err)
	}
	if text := out.String(); !strings.Contains(text, "\nSIGNIN_TEST_A=1\n") || !strings.Contains(text, "\nSIGNIN_TEST_B=2\n") || !strings.Contains(text, "PATH=") {
		t.Fatalf("the environment: %q", text)
	}
	cat, err := New([]string{"/bin/cat"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	out.Reset()
	cat.SetStdin(strings.NewReader("typed"))
	cat.SetStdout(&out)
	cat.SetStderr(io.Discard)
	if err := cat.Run(); err != nil || out.String() != "typed" {
		t.Fatalf("the terminal was not handed over: %q %v", out.String(), err)
	}
	ls, err := New([]string{"/bin/ls", "/no/such/place"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var errs bytes.Buffer
	ls.SetStdin(strings.NewReader(""))
	ls.SetStdout(io.Discard)
	ls.SetStderr(&errs)
	if err := ls.Run(); err == nil || errs.Len() == 0 {
		t.Fatalf("stderr was not handed over: %q %v", errs.String(), err)
	}
}
