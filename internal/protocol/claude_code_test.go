package protocol

import (
	"errors"
	"maps"
	"slices"
	"testing"
)

func TestTheSignInMustStartTheClaudeCodeTheEngineFound(t *testing.T) {
	good := ClaudeCodeStatus{Installed: true, Enabled: true, Executable: "/opt/claude/bin/claude",
		SignIn: ClaudeCodeSignIn{Argv: []string{"/opt/claude/bin/claude", "auth", "login"}, Env: map[string]string{"CLAUDE_CONFIG_DIR": "/opt/claude/config"}}}
	argv, env, err := good.SignInProgram()
	if err != nil || !slices.Equal(argv, good.SignIn.Argv) || !maps.Equal(env, good.SignIn.Env) {
		t.Fatalf("the reported sign-in was refused: %v %v %v", argv, env, err)
	}
	argv[0], env["CLAUDE_CONFIG_DIR"] = "changed", "changed"
	if good.SignIn.Argv[0] == "changed" || good.SignIn.Env["CLAUDE_CONFIG_DIR"] == "changed" {
		t.Fatal("the program shares the status's argv or environment")
	}
	for name, change := range map[string]func(*ClaudeCodeStatus){
		"another program":  func(s *ClaudeCodeStatus) { s.SignIn.Argv = []string{"/usr/bin/env", "claude"} },
		"a PATH lookup":    func(s *ClaudeCodeStatus) { s.Executable, s.SignIn.Argv = "claude", []string{"claude", "auth", "login"} },
		"no program":       func(s *ClaudeCodeStatus) { s.SignIn.Argv = nil },
		"no executable":    func(s *ClaudeCodeStatus) { s.Executable = "" },
		"an empty name":    func(s *ClaudeCodeStatus) { s.SignIn.Env = map[string]string{"": "x"} },
		"an = in a name":   func(s *ClaudeCodeStatus) { s.SignIn.Env = map[string]string{"A=B": "x"} },
		"a NUL in a name":  func(s *ClaudeCodeStatus) { s.SignIn.Env = map[string]string{"A\x00": "x"} },
		"a NUL in a value": func(s *ClaudeCodeStatus) { s.SignIn.Env = map[string]string{"A": "x\x00y"} },
	} {
		s := good
		s.SignIn.Argv, s.SignIn.Env = slices.Clone(good.SignIn.Argv), maps.Clone(good.SignIn.Env)
		change(&s)
		if _, _, err := s.SignInProgram(); !errors.Is(err, ErrProtocol) {
			t.Errorf("%s was accepted: %v", name, err)
		}
	}
	for _, tc := range []struct {
		s     ClaudeCodeStatus
		ready bool
	}{
		{ClaudeCodeStatus{Installed: true, Enabled: true, SignedIn: true}, true},
		{ClaudeCodeStatus{Enabled: true, SignedIn: true}, false},
		{ClaudeCodeStatus{Installed: true, SignedIn: true}, false},
		{ClaudeCodeStatus{Installed: true, Enabled: true}, false},
	} {
		if tc.s.Ready() != tc.ready {
			t.Errorf("%+v ready %v", tc.s, !tc.ready)
		}
	}
}
