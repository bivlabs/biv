package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"

	"github.com/bivlabs/biv/internal/activation"
)

func restoreFake(t *testing.T, check string, checkCode int, reply string, code int) (restoreCommand, *bytes.Buffer, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	exe := filepath.Join(dir, "biv-core")
	for name, body := range map[string]string{".check": check, ".reply": reply} {
		if err := os.WriteFile(exe+name, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" --- >> \"$0.args\"\n" +
		"case \" $* \" in *\" --check \"*) cat \"$0.check\"; exit " + strconv.Itoa(checkCode) + ";; esac\n" +
		"cat \"$0.reply\"\nexit " + strconv.Itoa(code) + "\n"
	if err := os.WriteFile(exe, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(script))
	reg, err := json.Marshal(activation.Registration{Version: 1, Executable: exe, SHA256: hex.EncodeToString(sum[:]),
		Directory: filepath.Join(dir, "data"), CapabilityFile: filepath.Join(dir, "client.json")})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "runtime.json")
	if err := os.WriteFile(path, reg, 0o600); err != nil {
		t.Fatal(err)
	}
	out := &bytes.Buffer{}
	return restoreCommand{out: out, registration: path, language: func(context.Context) string { return "en" }}, out, exe + ".args"
}

func restoreCalls(t *testing.T, argsFile string) int {
	t.Helper()
	args, err := os.ReadFile(argsFile)
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return bytes.Count(args, []byte("---\n"))
}

const restoreReady = `{"state":"ready","backup_created":"2026-12-01T12:00:00Z","running":true}`

func restoreKeys(lines []restoreLine) []string {
	var keys []string
	for _, line := range lines {
		keys = append(keys, line.key)
	}
	return keys
}

func TestRestoreSaysOnlyTheLinesThatApply(t *testing.T) {
	kept := []activation.RestoreItem{{Kind: "setting", Key: "user_language", Outcome: "kept"}}
	for name, tc := range map[string]struct {
		receipt activation.RestoreReceipt
		want    []string
	}{
		"signed in, nothing to type": {activation.RestoreReceipt{State: "restored", SignedIn: true, Items: kept}, []string{"done", "kept_one"}},
		"two kept":                   {activation.RestoreReceipt{State: "restored", SignedIn: true, Items: append(kept, kept...)}, []string{"done", "kept"}},
		"no sign-in, secrets": {activation.RestoreReceipt{State: "restored", RetypeSecrets: 3, Items: []activation.RestoreItem{
			{Kind: "setting", Key: "consent:site/a", Outcome: "brought_back", OverFresh: true},
			{Kind: "conversation", Key: "runs/r2.jsonl", Outcome: "kept_removed"}}}, []string{"done", "over_fresh", "kept_removed_one", "secrets_sign_in"}},
		"signed in, secrets":     {activation.RestoreReceipt{State: "restored", SignedIn: true, RetypeSecrets: 2}, []string{"done", "secrets"}},
		"signed in, one secret":  {activation.RestoreReceipt{State: "restored", SignedIn: true, RetypeSecrets: 1}, []string{"done", "secrets_one"}},
		"no sign-in, one secret": {activation.RestoreReceipt{State: "restored", RetypeSecrets: 1}, []string{"done", "secrets_sign_in_one"}},
		"asked again once": {activation.RestoreReceipt{State: "restored", SignedIn: true,
			Counts: map[string]map[string]int{"setting": {"asks_again": 1}}}, []string{"done", "asks_again_one"}},
		"asked again": {activation.RestoreReceipt{State: "restored", SignedIn: true,
			Counts: map[string]map[string]int{"setting": {"asks_again": 2}}}, []string{"done", "asks_again"}},
		"no sign-in, nothing to type": {activation.RestoreReceipt{State: "restored"}, []string{"done", "sign_in"}},
		"nothing":                     {activation.RestoreReceipt{State: "nothing_to_do", SignedIn: true}, []string{"nothing"}},
		"start failed":                {activation.RestoreReceipt{State: "restored", SignedIn: true, Restart: "failed"}, []string{"done", "restart_failed"}},
		"refused is told":             {activation.RestoreReceipt{State: "refused", Reason: "busy"}, nil},
	} {
		if got := restoreKeys(restoreLines("en", tc.receipt)); !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%s: lines %v, want %v", name, got, tc.want)
		}
	}
}

func TestRestoreListsAFewNamesThenHowManyMore(t *testing.T) {
	var items []activation.RestoreItem
	for _, key := range []string{"user_language", "roster_default", "roster_slot", "default_effort", "consent:site/a", "consent:site/b"} {
		items = append(items, activation.RestoreItem{Kind: "setting", Key: key, Outcome: "kept"})
	}
	items = append(items, activation.RestoreItem{Kind: "conversation", Key: "runs/r1.jsonl", Outcome: "kept"},
		activation.RestoreItem{Kind: "conversation", Key: "runs/r2.jsonl", Outcome: "kept"})
	shown, more := restoreNames("ko", items)
	if len(shown) != restoreShown || more != len(items)-restoreShown {
		t.Fatalf("shown %d, more %d", len(shown), more)
	}
	if shown, more := restoreNames("en", items[6:]); len(shown) != 1 || more != 0 {
		t.Fatalf("one name for the same kind of thing: %d %d", len(shown), more)
	}
}

func TestRestoreRunsThePinnedEngine(t *testing.T) {
	reply := `{"state":"restored","backup_created":"x","counts":{"memory":{"brought_back":2}},"items":[],"retype_secrets":0,"signed_in":true}`
	r, out, argsFile := restoreFake(t, restoreReady, 0, reply, 0)
	file := filepath.Join(t.TempDir(), "biv-backup.tar.gz")
	if err := restoreBackup(t.Context(), r, []string{"--json", file}); err != nil {
		t.Fatal(err)
	}
	var got, want activation.RestoreReceipt
	if err := errors.Join(json.Unmarshal(out.Bytes(), &got), json.Unmarshal([]byte(reply), &want)); err != nil {
		t.Fatal(err)
	}
	if a, b := restoreJSON(t, got), restoreJSON(t, want); !bytes.Equal(a, b) {
		t.Fatalf("json receipt %s, want %s", a, b)
	}
	args, err := os.ReadFile(argsFile)
	if err != nil || restoreCalls(t, argsFile) != 2 ||
		!bytes.Contains(args, []byte("storage\nrestore\n--from\n"+file+"\n--check\n---\n--data-dir")) ||
		!bytes.HasSuffix(args, []byte("storage\nrestore\n--from\n"+file+"\n---\n")) {
		t.Fatalf("args %q %v", args, err)
	}
}

func TestRestoreSaysAStopOnlyWhenOneFollows(t *testing.T) {
	if restoreOpening(activation.RestoreReceipt{State: "ready", Running: true}) != "before" ||
		restoreOpening(activation.RestoreReceipt{State: "ready"}) != "before_quiet" {
		t.Fatal("opening lines")
	}
}

func TestRestoreRefusalsAreKinds(t *testing.T) {
	for _, kind := range []string{"damaged", "newer", "busy", "no_room"} {
		r, out, argsFile := restoreFake(t, `{"state":"refused","reason":"`+kind+`","running":true}`, 1, `{}`, 0)
		var refused *openError
		if err := restoreBackup(t.Context(), r, []string{"backup.tar.gz"}); !errors.As(err, &refused) || refused.kind != kind {
			t.Fatalf("%s: %v", kind, err)
		}
		if out.Len() != 0 || restoreCalls(t, argsFile) != 1 {
			t.Fatalf("%s: printed %d bytes before the refusal, %d engine calls", kind, out.Len(), restoreCalls(t, argsFile))
		}
	}
	r, _, _ := restoreFake(t, restoreReady, 0, `{"state":"failed","restart":"started"}`, 1)
	var failed *openError
	if err := restoreBackup(t.Context(), r, []string{"backup.tar.gz"}); !errors.As(err, &failed) || failed.kind != "failed" {
		t.Fatalf("failed: %v", err)
	}
	r, _, argsFile := restoreFake(t, restoreReady, 0, `{}`, 0)
	for _, args := range [][]string{nil, {"a", "b"}, {"--unknown", "a"}} {
		if err := restoreBackup(t.Context(), r, args); !errors.Is(err, errUsage) {
			t.Fatalf("usage %v: %v", args, err)
		}
	}
	if restoreCalls(t, argsFile) != 0 {
		t.Fatal("the engine ran for a usage error")
	}
	r.registration = filepath.Join(t.TempDir(), "runtime.json")
	if err := restoreBackup(t.Context(), r, []string{"backup.tar.gz"}); !errors.Is(err, activation.ErrNotSetUp) {
		t.Fatalf("not set up: %v", err)
	}
}

func restoreJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
