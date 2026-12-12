package activation_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/activation"
)

func loginStartEngine(t *testing.T) activation.Registration {
	t.Helper()
	dir := t.TempDir()
	exe := filepath.Join(dir, "biv-core")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$0.args\"\n" +
		"[ \"$BIV_TEST_LOGIN_START_REPLY\" = fail ] && { echo 'biv-core: refused' >&2; exit 1; }\n" +
		"printf '%s\\n' \"$BIV_TEST_LOGIN_START_REPLY\"\n"
	if err := os.WriteFile(exe, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(script))
	return activation.Registration{Version: 1, Executable: exe, SHA256: hex.EncodeToString(sum[:]), Directory: filepath.Join(dir, "data")}
}

func TestLoginStartRunsOnlyThePinnedEngine(t *testing.T) {
	reg := loginStartEngine(t)
	t.Setenv("BIV_TEST_LOGIN_START_REPLY", `{"state":"on","changed":true}`)
	state, err := activation.LoginStart(t.Context(), reg, "on")
	if err != nil || state != "on" {
		t.Fatal(state, err)
	}
	args, err := os.ReadFile(reg.Executable + ".args")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(string(args)); !slices.Equal(got, []string{"--data-dir", reg.Directory, "login-start", "on", "--json"}) {
		t.Fatal(got)
	}
	for _, reply := range []string{`{"state":"maybe"}`, `not json`, "fail"} {
		t.Setenv("BIV_TEST_LOGIN_START_REPLY", reply)
		if state, err := activation.LoginStart(t.Context(), reg, "status"); err == nil {
			t.Fatal(reply, state)
		}
	}
	reg.SHA256 = strings.Repeat("0", 64)
	if _, err := activation.LoginStart(t.Context(), reg, "status"); !errors.Is(err, activation.ErrBuildChanged) {
		t.Fatal(err)
	}
}
