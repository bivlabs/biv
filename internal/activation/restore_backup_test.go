package activation_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/bivlabs/biv/internal/activation"
)

func restoreEngine(t *testing.T) activation.Registration {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	exe := filepath.Join(dir, "biv-core")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$0.args\"\nprintf '%s\\n' \"$BIV_TEST_RESTORE_REPLY\"\nexit \"${BIV_TEST_RESTORE_EXIT:-0}\"\n"
	if err := os.WriteFile(exe, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(script))
	return activation.Registration{Version: 1, Executable: exe, SHA256: hex.EncodeToString(sum[:]), Directory: filepath.Join(dir, "data")}
}

func TestRestoreBackupRunsOnlyThePinnedEngine(t *testing.T) {
	reg := restoreEngine(t)
	file := filepath.Join(t.TempDir(), "biv-backup.tar.gz")
	t.Setenv("BIV_TEST_RESTORE_REPLY", `{"state":"restored","counts":{"setting":{"brought_back":1}},"items":[{"kind":"setting","key":"consent:site/a","outcome":"brought_back","over_fresh":true}],"retype_secrets":2,"signed_in":true,"restart":"started"}`)
	receipt, err := activation.RestoreBackup(t.Context(), reg, file, false)
	if err != nil || receipt.State != "restored" || receipt.Counts["setting"]["brought_back"] != 1 || len(receipt.Items) != 1 ||
		!receipt.Items[0].OverFresh || receipt.RetypeSecrets != 2 || !receipt.SignedIn || receipt.Restart != "started" {
		t.Fatalf("%+v %v", receipt, err)
	}
	args, err := os.ReadFile(reg.Executable + ".args")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(string(args)); !slices.Equal(got, []string{"--data-dir", reg.Directory, "storage", "restore", "--from", file}) {
		t.Fatal(got)
	}
	if _, err := activation.RestoreBackup(t.Context(), reg, file, true); err != nil {
		t.Fatal(err)
	}
	if args, err := os.ReadFile(reg.Executable + ".args"); err != nil ||
		!slices.Equal(strings.Fields(string(args)), []string{"--data-dir", reg.Directory, "storage", "restore", "--from", file, "--check"}) {
		t.Fatalf("check args %q %v", args, err)
	}
	t.Setenv("BIV_TEST_RESTORE_REPLY", `{"state":"refused","reason":"damaged"}`)
	t.Setenv("BIV_TEST_RESTORE_EXIT", "1")
	if receipt, err := activation.RestoreBackup(t.Context(), reg, file, false); err == nil || receipt.Reason != "damaged" {
		t.Fatalf("refusal %+v %v", receipt, err)
	}
	t.Setenv("BIV_TEST_RESTORE_REPLY", "not json")
	if receipt, err := activation.RestoreBackup(t.Context(), reg, file, false); err == nil || receipt.State != "" {
		t.Fatalf("unreadable %+v %v", receipt, err)
	}
	storageArgs := reg.Executable + ".args"
	if err := os.Remove(storageArgs); err != nil {
		t.Fatal(err)
	}
	reg.SHA256 = strings.Repeat("0", 64)
	if _, err := activation.RestoreBackup(t.Context(), reg, file, false); !errors.Is(err, activation.ErrBuildChanged) {
		t.Fatal(err)
	}
	if _, err := os.Stat(storageArgs); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a changed engine ran")
	}
}

func TestRestoreBackupInterruptsTheEngineWhenCancelled(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	exe := filepath.Join(dir, "biv-core")
	for _, fifo := range []string{exe + ".ready", exe + ".hold"} {
		if err := syscall.Mkfifo(fifo, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	script := "#!/bin/sh\n" +
		"trap 'echo interrupted > \"$0.got\"; echo \"{\\\"state\\\":\\\"failed\\\",\\\"restart\\\":\\\"started\\\"}\"; kill $hold; exit 1' INT\n" +
		"cat \"$0.hold\" > /dev/null &\nhold=$!\necho ready > \"$0.ready\"\nwait $hold\n"
	if err := os.WriteFile(exe, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(script))
	reg := activation.Registration{Version: 1, Executable: exe, SHA256: hex.EncodeToString(sum[:]), Directory: filepath.Join(dir, "data")}
	ctx, cancel := context.WithCancel(t.Context())
	type outcome struct {
		receipt activation.RestoreReceipt
		err     error
	}
	done := make(chan outcome, 1)
	go func() {
		receipt, err := activation.RestoreBackup(ctx, reg, filepath.Join(dir, "backup.tar.gz"), false)
		done <- outcome{receipt, err}
	}()
	ready, err := os.ReadFile(exe + ".ready")
	if err != nil || strings.TrimSpace(string(ready)) != "ready" {
		t.Fatalf("ready %q %v", ready, err)
	}
	cancel()
	var got outcome
	select {
	case got = <-done:
	case <-t.Context().Done():
		t.Fatal("the restore did not return")
	}
	mark, err := os.ReadFile(exe + ".got")
	if err != nil || strings.TrimSpace(string(mark)) != "interrupted" || got.err == nil || got.receipt.State != "failed" || got.receipt.Restart != "started" {
		t.Fatalf("mark %q %v, outcome %+v", mark, err, got)
	}
}
