package credentials

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
)

func keyFileExists(t *testing.T, v *Vault) bool {
	t.Helper()
	_, err := os.Lstat(filepath.Join(v.dir, keyFileName))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil
}

func TestKeychainFailuresNeverReplaceExistingCredentials(t *testing.T) {
	for _, broken := range []string{"missing", "denied", "malformed", "short-key", "wrong-key"} {
		t.Run(broken, func(t *testing.T) {
			v, native, original, _ := legacyVault(t)
			path := filepath.Join(v.dir, "openai-oauth.credential")
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			cause := errors.New(original.AccessToken)
			v.run = func(context.Context, []string) ([]byte, error) {
				switch broken {
				case "missing":
					return nil, errKeyMissing
				case "denied":
					return nil, cause
				case "malformed":
					return []byte(original.AccessToken), nil
				case "short-key":
					return []byte(base64.StdEncoding.EncodeToString(make([]byte, 31))), nil
				default:
					return []byte(base64.StdEncoding.EncodeToString(make([]byte, 32))), nil
				}
			}
			_, loadErr := v.Load(t.Context(), provider.OpenAI, provider.OAuth)
			if loadErr == nil || strings.Contains(loadErr.Error(), original.AccessToken) {
				t.Fatal("invalid Keychain state was accepted or leaked")
			}
			if keyFileExists(t, v) {
				t.Fatal("an unusable Keychain key was written to the key file")
			}
			if broken == "wrong-key" {
				return
			}
			saveErr := v.Save(t.Context(), provider.Anthropic, sampleCredential(provider.APIKey))
			if saveErr == nil || strings.Contains(saveErr.Error(), original.AccessToken) {
				t.Fatal("save accepted invalid Keychain state or leaked")
			}
			if broken == "denied" && !errors.Is(saveErr, cause) {
				t.Fatal("native failure cause was lost")
			}
			if broken == "missing" && !errors.Is(loadErr, provider.ErrCredentials) {
				t.Fatal("missing key did not classify missing credentials")
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(before, after) || keyFileExists(t, v) {
				t.Fatal("Keychain failure altered the existing record or created a key")
			}
			v.run = native.run
			got, err := v.Load(t.Context(), provider.OpenAI, provider.OAuth)
			if err != nil || got != original {
				t.Fatal("existing record was stranded by a new key")
			}
		})
	}
}

func TestMigrationMovesKeychainKeyIntoKeyFile(t *testing.T) {
	v, native, original, key := legacyVault(t)
	account := vaultAccount(t, v)
	got, err := v.Load(t.Context(), provider.OpenAI, provider.OAuth)
	if err != nil || got != original {
		t.Fatalf("migrating load failed: %v", err)
	}
	want := [][]string{
		{"find-generic-password", "-s", keychainService, "-a", account, "-w"},
		{"delete-generic-password", "-s", keychainService, "-a", account},
	}
	if !slices.EqualFunc(native.commands, want, slices.Equal) {
		t.Fatalf("unexpected Keychain commands: %q", native.commands)
	}
	if len(native.items) != 0 {
		t.Fatal("the legacy Keychain item was kept after a verified key file")
	}
	path := filepath.Join(v.dir, keyFileName)
	data, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(data, append([]byte(keyFileHeader), key...)) {
		t.Fatal("the key file does not hold the Keychain key")
	}
	if info, err := os.Lstat(path); err != nil || info.Mode() != 0600 {
		t.Fatal("the key file is not a private regular file")
	}
	v.run = noKeychain(t)
	if got, err := v.Load(t.Context(), provider.OpenAI, provider.OAuth); err != nil || got != original {
		t.Fatalf("record did not open from the key file: %v", err)
	}
	if err := v.Save(t.Context(), provider.Anthropic, sampleCredential(provider.APIKey)); err != nil {
		t.Fatal(err)
	}
	if warnings(v) != "" {
		t.Fatalf("a clean migration warned: %s", warnings(v))
	}
}

func TestMigrationKeepsKeychainKeyThatOpensNoRecord(t *testing.T) {
	v, native, _, _ := legacyVault(t)
	account := vaultAccount(t, v)
	native.items[account] = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	if _, err := v.Load(t.Context(), provider.OpenAI, provider.OAuth); !errors.Is(err, errRecord) {
		t.Fatalf("a wrong Keychain key opened the record: %v", err)
	}
	if keyFileExists(t, v) || len(native.items) != 1 || len(native.commands) != 1 {
		t.Fatalf("an unverified key was written or its item removed: %q", native.commands)
	}
	if !strings.Contains(warnings(v), "opens no credential record") {
		t.Fatal("the skipped migration was not reported")
	}
}

func TestMigrationFileFailureKeepsKeychainItem(t *testing.T) {
	for _, failure := range []string{"write", "read-back"} {
		t.Run(failure, func(t *testing.T) {
			v, native, original, _ := legacyVault(t)
			v.writeKey = func(ctx context.Context, root *os.Root, key []byte) error {
				if failure == "write" {
					return errors.New("disk full")
				}
				return v.writeKeyFile(ctx, root, bytes.Repeat([]byte{9}, len(key)))
			}
			got, err := v.Load(t.Context(), provider.OpenAI, provider.OAuth)
			if err != nil || got != original {
				t.Fatalf("a failed key file broke the Keychain read: %v", err)
			}
			if keyFileExists(t, v) || len(native.items) != 1 || len(native.commands) != 1 {
				t.Fatalf("a failed key file was kept or the item removed: %q", native.commands)
			}
			if !strings.Contains(warnings(v), "vault key stays in the Keychain") {
				t.Fatal("the failed migration was not reported")
			}
		})
	}
}

func TestMigrationRemovalFailureStillReads(t *testing.T) {
	v, native, original, _ := legacyVault(t)
	account := vaultAccount(t, v)
	native.deleteErr = errors.New("denied")
	got, err := v.Load(t.Context(), provider.OpenAI, provider.OAuth)
	if err != nil || got != original {
		t.Fatalf("a failed removal broke the read: %v", err)
	}
	if !keyFileExists(t, v) || len(native.items) != 1 {
		t.Fatal("the verified key file was lost")
	}
	command := `security delete-generic-password -s "Biv credential vault v1" -a ` + account
	if !strings.Contains(warnings(v), "legacy Keychain item remains") || !strings.Contains(warnings(v), command) {
		t.Fatalf("the leftover item was not reported with its removal command: %s", warnings(v))
	}
	v.run = noKeychain(t)
	if _, err := v.Load(t.Context(), provider.OpenAI, provider.OAuth); err != nil {
		t.Fatal(err)
	}
}

func TestRecordsWithoutAnyKeyStayMissing(t *testing.T) {
	v, native, _, _ := legacyVault(t)
	clear(native.items)
	if _, err := v.Load(t.Context(), provider.OpenAI, provider.OAuth); !errors.Is(err, provider.ErrCredentials) {
		t.Fatalf("records without a key were not missing credentials: %v", err)
	}
	if err := v.Save(t.Context(), provider.Anthropic, sampleCredential(provider.APIKey)); !errors.Is(err, errKeyMissing) {
		t.Fatalf("a new key was created beside existing records: %v", err)
	}
	if keyFileExists(t, v) || len(native.items) != 0 {
		t.Fatal("a key was created for stranded records")
	}
	for _, command := range native.commands {
		if command[0] != "find-generic-password" {
			t.Fatalf("unexpected Keychain command: %q", command)
		}
	}
}

func TestKeyFileIsTheOnlyKeyOnceItExists(t *testing.T) {
	v, native, original := savedVault(t)
	native.items[vaultAccount(t, v)] = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{5}, 32))
	if got, err := v.Load(t.Context(), provider.OpenAI, provider.OAuth); err != nil || got != original {
		t.Fatalf("the key file did not open its record: %v", err)
	}
	if err := v.Save(t.Context(), provider.Anthropic, sampleCredential(provider.OAuth)); err != nil {
		t.Fatal(err)
	}
	if native.calls != 0 {
		t.Fatal("a vault with a key file accessed the Keychain")
	}
}

func TestKeychainCommandsAreBounded(t *testing.T) {
	v, native, _, _ := legacyVault(t)
	var remaining []time.Duration
	v.run = func(ctx context.Context, args []string) ([]byte, error) {
		deadline, ok := ctx.Deadline()
		if !ok {
			t.Error("a Keychain command had no deadline")
		}
		remaining = append(remaining, time.Until(deadline))
		return native.run(ctx, args)
	}
	if _, err := v.Load(t.Context(), provider.OpenAI, provider.OAuth); err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 2 {
		t.Fatalf("expected the find and delete commands, got %d", len(remaining))
	}
	for _, left := range remaining {
		if left <= 0 || left > securityTimeout {
			t.Fatalf("a Keychain command was not bounded by %v: %v", securityTimeout, left)
		}
	}
}

func TestNativeMissingExitStatusIsClassified(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestExitStatusHelper$")
	cmd.Env = append(os.Environ(), "BIV_CORE_TEST_EXIT_44=1")
	nativeErr := cmd.Run()
	var exit *exec.ExitError
	if !errors.As(nativeErr, &exit) || exit.ExitCode() != 44 {
		t.Fatal("could not construct native exit status fixture")
	}
	v, _ := testVault(t)
	v.run = func(context.Context, []string) ([]byte, error) { return nil, nativeErr }
	if _, err := v.readKey(t.Context(), "synthetic-vault"); !errors.Is(err, provider.ErrCredentials) {
		t.Fatal("native item-not-found exit status was not classified")
	}
	if err := v.deleteLegacyKey(t.Context(), "synthetic-vault"); err != nil {
		t.Fatal("removing an item that is already gone failed")
	}
}

func TestExitStatusHelper(t *testing.T) {
	if os.Getenv("BIV_CORE_TEST_EXIT_44") == "1" {
		os.Exit(44)
	}
}
