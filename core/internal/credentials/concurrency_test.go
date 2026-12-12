package credentials

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestConcurrentCreatorsEndWithOneKey(t *testing.T) {
	v, native := testVault(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	writes := 0
	v.writeKey = func(ctx context.Context, root *os.Root, key []byte) error {
		writes++
		close(entered)
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
		return v.writeKeyFile(ctx, root, key)
	}
	c := sampleCredential(provider.APIKey)
	go func() { done <- v.Save(ctx, provider.OpenAI, c) }()
	defer func() {
		cancel()
		if done != nil {
			<-done
		}
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("first writer did not reach key creation")
	}
	other := New(v.dir)
	other.run = noKeychain(t)
	if err := other.Save(ctx, provider.Anthropic, sampleCredential(provider.APIKey)); !errors.Is(err, syscall.EWOULDBLOCK) {
		t.Fatalf("competing instance did not fail with lock contention: %v", err)
	}
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestVaultLockHelper$")
	cmd.Env = append(os.Environ(), "BIV_TEST_LOCK_DIR="+v.dir)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("cross-process lock contract failed: %v\n%s", err, output)
	}
	close(release)
	select {
	case err := <-done:
		done = nil
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("first writer failed to finish")
	}
	got, err := other.Load(t.Context(), provider.OpenAI, provider.APIKey)
	if err != nil || got != c {
		t.Fatalf("serialized creation did not produce a readable record: %v", err)
	}
	if err := other.Save(t.Context(), provider.Anthropic, sampleCredential(provider.APIKey)); err != nil {
		t.Fatal("lock was not released")
	}
	if writes != 1 || native.calls != 0 {
		t.Fatal("serialized creation wrote more than one key or used the Keychain")
	}
}

func TestLoadMigrationHoldsTheVaultLock(t *testing.T) {
	v, native, original, _ := legacyVault(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	blocked := false
	v.run = func(ctx context.Context, args []string) ([]byte, error) {
		if !blocked {
			blocked = true
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return native.run(ctx, args)
	}
	go func() {
		_, err := v.Load(ctx, provider.OpenAI, provider.OAuth)
		done <- err
	}()
	defer func() {
		cancel()
		if done != nil {
			<-done
		}
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("the migrating load did not reach the Keychain")
	}
	writer := New(v.dir)
	writer.run = native.run
	if err := writer.Save(ctx, provider.Anthropic, sampleCredential(provider.APIKey)); !errors.Is(err, syscall.EWOULDBLOCK) {
		t.Fatalf("a save ran during a load's migration: %v", err)
	}
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestVaultLockHelper$")
	cmd.Env = append(os.Environ(), "BIV_TEST_LOCK_DIR="+v.dir)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("another process mutated during a migration: %v\n%s", err, output)
	}
	reader := New(v.dir)
	reader.run = native.run
	if got, err := reader.Load(ctx, provider.OpenAI, provider.OAuth); err != nil || got != original {
		t.Fatalf("a concurrent read did not fall back to the Keychain key: %v", err)
	}
	if keyFileExists(t, v) || len(native.items) != 1 {
		t.Fatal("a read that could not take the lock migrated")
	}
	close(release)
	select {
	case err := <-done:
		done = nil
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("the migrating load did not finish")
	}
	if !keyFileExists(t, v) || len(native.items) != 0 {
		t.Fatal("the load did not migrate the key")
	}
}

func TestVaultLockHelper(t *testing.T) {
	dir := os.Getenv("BIV_TEST_LOCK_DIR")
	if dir == "" {
		return
	}
	v := New(dir)
	v.run = func(context.Context, []string) ([]byte, error) {
		t.Fatal("a contending process reached Keychain")
		return nil, nil
	}
	if err := v.Save(t.Context(), provider.OpenAI, sampleCredential(provider.APIKey)); !errors.Is(err, syscall.EWOULDBLOCK) {
		t.Fatalf("process did not honor the vault lock: %v", err)
	}
}
