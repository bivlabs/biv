package credentials

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestUnsafeFilesystemEntriesAreRejectedBeforeKeychain(t *testing.T) {
	for _, kind := range []string{"directory-permission", "file-permission", "symlink", "directory", "fifo", "hardlink"} {
		t.Run(kind, func(t *testing.T) {
			v, native, c := savedVault(t)
			path := filepath.Join(v.dir, "openai-oauth.credential")
			switch kind {
			case "directory-permission":
				if err := os.Chmod(v.dir, 0755); err != nil {
					t.Fatal(err)
				}
			case "file-permission":
				if err := os.Chmod(path, 0644); err != nil {
					t.Fatal(err)
				}
			case "hardlink":
				if err := os.Link(path, filepath.Join(v.dir, "other")); err != nil {
					t.Fatal(err)
				}
			default:
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				var err error
				switch kind {
				case "symlink":
					err = os.Symlink(".lock", path)
				case "directory":
					err = os.Mkdir(path, 0700)
				case "fifo":
					err = syscall.Mkfifo(path, 0600)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			before := native.calls
			_, loadErr := v.Load(t.Context(), provider.OpenAI, provider.OAuth)
			saveErr := v.Save(t.Context(), provider.OpenAI, c)
			_, statusErr := v.Configured(provider.OpenAI, provider.OAuth)
			deleteErr := v.Delete(t.Context(), provider.OpenAI, provider.OAuth)
			for _, err := range []error{loadErr, saveErr, statusErr, deleteErr} {
				if err == nil || errors.Is(err, provider.ErrCredentials) {
					t.Fatalf("unsafe entry was accepted or classified as missing: %v", err)
				}
			}
			if native.calls != before {
				t.Fatal("unsafe filesystem entry accessed Keychain")
			}
		})
	}
}

func TestInvalidVaultLocationsAreRejected(t *testing.T) {
	for _, dir := range []string{"", ".", "relative/path", "/"} {
		v := New(dir)
		v.run = noKeychain(t)
		if err := v.Save(t.Context(), provider.OpenAI, sampleCredential(provider.APIKey)); !errors.Is(err, provider.ErrInvalidInput) {
			t.Fatalf("invalid location was accepted: %v", err)
		}
	}
	v, native, _ := savedVault(t)
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(v.dir, alias); err != nil {
		t.Fatal(err)
	}
	v.dir = alias
	before := native.calls
	if _, err := v.Configured(provider.OpenAI, provider.OAuth); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("symlink vault root was accepted: %v", err)
	}
	if native.calls != before {
		t.Fatal("symlink root accessed Keychain")
	}
}

func TestUnsafeLockCannotRedirectMutations(t *testing.T) {
	for _, kind := range []string{"symlink", "permissions"} {
		t.Run(kind, func(t *testing.T) {
			v, native, c := savedVault(t)
			lock := filepath.Join(v.dir, ".lock")
			if kind == "symlink" {
				if err := os.Remove(lock); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("openai-oauth.credential", lock); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Chmod(lock, 0644); err != nil {
				t.Fatal(err)
			}
			before := native.calls
			if err := v.Save(t.Context(), provider.OpenAI, c); err == nil {
				t.Fatal("save accepted an unsafe lock")
			}
			if err := v.Delete(t.Context(), provider.OpenAI, provider.OAuth); err == nil {
				t.Fatal("delete accepted an unsafe lock")
			}
			if native.calls != before {
				t.Fatal("unsafe lock accessed Keychain")
			}
		})
	}
}

func TestCancellationBeforeRenamePreservesPreviousRecord(t *testing.T) {
	v, native, original, _ := legacyVault(t)
	path := filepath.Join(v.dir, "openai-oauth.credential")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	v.run = func(ctx context.Context, args []string) ([]byte, error) {
		output, err := native.run(ctx, args)
		cancel()
		return output, err
	}
	if err := v.Save(ctx, provider.OpenAI, sampleCredential(provider.OAuth)); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled replacement reported success: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("cancelled replacement changed previous ciphertext")
	}
	entries, err := os.ReadDir(v.dir)
	if err != nil || len(entries) != 2 {
		t.Fatal("cancelled replacement left a temporary record")
	}
	v.run = native.run
	got, err := v.Load(t.Context(), provider.OpenAI, provider.OAuth)
	if err != nil || got != original {
		t.Fatal("cancelled replacement damaged the previous credential")
	}
}

func TestRenameFailureRemovesTemporaryCiphertext(t *testing.T) {
	v, _ := testVault(t)
	target := filepath.Join(v.dir, "openai-api-key.credential")
	v.writeKey = func(ctx context.Context, root *os.Root, key []byte) error {
		err := v.writeKeyFile(ctx, root, key)
		if err == nil {
			err = os.Mkdir(target, 0700)
		}
		return err
	}
	if err := v.Save(t.Context(), provider.OpenAI, sampleCredential(provider.APIKey)); err == nil {
		t.Fatal("rename onto a directory reported success")
	}
	entries, err := os.ReadDir(v.dir)
	if err != nil || len(entries) != 3 {
		t.Fatal("failed rename left a temporary record")
	}
}
