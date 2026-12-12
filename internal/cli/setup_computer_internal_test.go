package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestComputerStateReadsTheProgramBesideBiv(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, "biv-computer")
	if err := os.WriteFile(program, []byte("computer program"), 0o755); err != nil {
		t.Fatal(err)
	}
	core := filepath.Join(dir, "biv-core")
	if err := os.WriteFile(core, []byte("core"), 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("computer program"))
	pin := hex.EncodeToString(sum[:])
	link, plain := filepath.Join(dir, "link"), filepath.Join(dir, "plain")
	if err := os.Symlink(program, link); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plain, []byte("computer program"), 0o644); err != nil {
		t.Fatal(err)
	}
	yes, no := true, false
	for _, tc := range []struct {
		name, program, pin, placement, want string
		coreBeside                          *bool
		noStarter                           bool
	}{
		{"ready with the installed bytes", program, pin, "ok", "ready", nil, false},
		{"ready without a recorded pin", program, "", "ok", "ready", nil, false},
		{"ready, and the program says a Biv Core is beside it", program, pin, "ok", "ready", &yes, false},
		{"missing", filepath.Join(dir, "none"), pin, "ok", "missing", nil, false},
		{"no path", "", "", "ok", "missing", nil, false},
		{"no Biv Core beside the program", program, pin, "ok", "missing", &no, false},
		{"a link", link, "", "ok", "unavailable", nil, false},
		{"not runnable", plain, "", "ok", "unavailable", nil, false},
		{"changed after installing", program, "00" + pin[2:], "ok", "unavailable", nil, false},
		{"no answer", program, pin, "", "unresponsive", nil, false},
		{"multiplexer", program, pin, "multiplexer", "unsupported", nil, false},
		{"remote login", program, pin, "remote_login", "unsupported", nil, false},
		{"no terminal", program, pin, "no_terminal", "unsupported", nil, false},
		{"a system that cannot run it", program, pin, "ok", "unsupported", nil, true},
	} {
		mac := setupMacPlace{program: tc.program, starter: computerFake{placement: tc.placement, coreBeside: tc.coreBeside}}
		if tc.noStarter {
			mac.starter = nil
		}
		if got := computerState(t.Context(), mac, tc.pin, core); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
}

func TestComputerStateChecksThePairOnResolvedPaths(t *testing.T) {
	install, elsewhere, bin := t.TempDir(), t.TempDir(), t.TempDir()
	program, core := filepath.Join(install, "biv-computer"), filepath.Join(install, "biv-core")
	other := filepath.Join(elsewhere, "biv-core")
	for _, file := range []string{program, core, other} {
		if err := os.WriteFile(file, []byte(filepath.Base(file)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	coreLink := filepath.Join(bin, "biv-core")
	if err := os.Symlink(core, coreLink); err != nil {
		t.Fatal(err)
	}
	lone := filepath.Join(elsewhere, "biv-computer")
	if err := os.WriteFile(lone, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	cloud := filepath.Join(t.TempDir(), "biv-computer")
	if err := os.WriteFile(cloud, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	yes := true
	for _, tc := range []struct {
		name, program, core, want string
		coreBeside                *bool
		anyCore                   bool
	}{
		{"the one beside", program, core, "ready", nil, false},
		{"the one beside, registered through a link", program, coreLink, "ready", nil, false},
		{"another folder's Biv Core", program, other, "mismatched", nil, false},
		{"another folder's, though one is beside", lone, core, "mismatched", &yes, false},
		{"none beside, and an older program says nothing", cloud, core, "missing", nil, false},
		{"no registered Biv Core", program, "", "mismatched", nil, false},
		{"a test place does not check the pair", program, other, "ready", nil, true},
	} {
		mac := setupMacPlace{program: tc.program, starter: computerFake{placement: "ok", coreBeside: tc.coreBeside}, anyCore: tc.anyCore}
		if got := computerState(t.Context(), mac, "", tc.core); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
}
