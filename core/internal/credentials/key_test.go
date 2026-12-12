package credentials

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func assertNoPendingFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".pending-") {
			t.Fatalf("a temporary file was left behind: %s", entry.Name())
		}
	}
}

func TestFreshVaultCreatesPrivateKeyFileWithoutKeychain(t *testing.T) {
	v, _ := testVault(t)
	v.run = noKeychain(t)
	want := sampleCredential(provider.OAuth)
	if err := v.Save(t.Context(), provider.OpenAI, want); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(v.dir, keyFileName)
	info, err := os.Lstat(path)
	if err != nil || info.Mode() != 0600 || info.Size() != int64(keyFileSize) ||
		info.Sys().(*syscall.Stat_t).Nlink != 1 {
		t.Fatalf("the key file is not a private single-link regular file: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil || !bytes.HasPrefix(data, []byte(keyFileHeader)) {
		t.Fatal("the key file does not carry its format header")
	}
	assertNoPendingFiles(t, v.dir)
	second := New(v.dir)
	second.run = noKeychain(t)
	if got, err := second.Load(t.Context(), provider.OpenAI, provider.OAuth); err != nil || got != want {
		t.Fatalf("a second vault on the directory did not read the same key: %v", err)
	}
}

func TestDamagedKeyFileIsAnErrorAndIsNeverReplaced(t *testing.T) {
	for _, damage := range []string{"short", "long", "header", "mode", "extra-link"} {
		t.Run(damage, func(t *testing.T) {
			v, native, _ := savedVault(t)
			path := filepath.Join(v.dir, keyFileName)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			switch damage {
			case "short":
				data = data[:len(data)-1]
			case "long":
				data = append(data, 0)
			case "header":
				data[0] ^= 0xff
			}
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			switch damage {
			case "mode":
				err = os.Chmod(path, 0644)
			case "extra-link":
				err = os.Link(path, filepath.Join(v.dir, "copy"))
			}
			if err != nil {
				t.Fatal(err)
			}
			native.items[vaultAccount(t, v)] = "unused"
			if _, err := v.Load(t.Context(), provider.OpenAI, provider.OAuth); err == nil {
				t.Fatal("a damaged key file was accepted")
			}
			if err := v.Save(t.Context(), provider.Anthropic, sampleCredential(provider.APIKey)); err == nil {
				t.Fatal("a save went ahead over a damaged key file")
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(after, data) {
				t.Fatal("a damaged key file was replaced")
			}
			if native.calls != 0 {
				t.Fatal("a damaged key file fell back to the Keychain")
			}
		})
	}
}

func TestKeyFilePlacementNeverReplacesAKey(t *testing.T) {
	v, _, original := savedVault(t)
	path := filepath.Join(v.dir, keyFileName)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	root, err := v.open(false)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := v.writeKeyFile(t.Context(), root, bytes.Repeat([]byte{3}, 32)); !errors.Is(err, os.ErrExist) {
		t.Fatalf("a second key file was placed over the first: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("the existing key file changed")
	}
	assertNoPendingFiles(t, v.dir)
	if got, err := v.Load(t.Context(), provider.OpenAI, provider.OAuth); err != nil || got != original {
		t.Fatal("the original key no longer opens its record")
	}
}

func TestKeyFileWriteFailureLeavesNoFile(t *testing.T) {
	v, _ := testVault(t)
	root, err := v.open(true)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := v.writeKeyFile(ctx, root, bytes.Repeat([]byte{4}, 32)); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled key write reported success: %v", err)
	}
	if keyFileExists(t, v) {
		t.Fatal("a cancelled key write placed a key file")
	}
	assertNoPendingFiles(t, v.dir)
}
