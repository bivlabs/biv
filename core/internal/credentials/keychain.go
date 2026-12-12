package credentials

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
)

const keychainService = "Biv credential vault v1"

var securityTimeout = 10 * time.Second

var errKeyMissing = fmt.Errorf("vault master key is missing: %w", provider.ErrCredentials)

type securityRunner func(context.Context, []string) ([]byte, error)

func runSecurity(ctx context.Context, args []string) ([]byte, error) {
	if runtime.GOOS != "darwin" {
		return nil, errors.New("native macOS Keychain is required")
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/security", args...)
	cmd.Stderr = io.Discard
	output, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return output, err
}

func (v *Vault) security(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, securityTimeout)
	defer cancel()
	return v.run(ctx, args)
}

func missingItem(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == 44
}

func (v *Vault) readKey(ctx context.Context, account string) ([]byte, error) {
	output, err := v.security(ctx, "find-generic-password", "-s", keychainService, "-a", account, "-w")
	defer clear(output)
	if err != nil {
		if missingItem(err) {
			return nil, errKeyMissing
		}
		return nil, failure("read native Keychain master key", err)
	}
	key, err := base64.StdEncoding.Strict().DecodeString(strings.TrimSuffix(string(output), "\n"))
	if err != nil || len(key) != 32 {
		clear(key)
		return nil, errors.New("invalid native Keychain master key")
	}
	return key, nil
}

func (v *Vault) deleteLegacyKey(ctx context.Context, account string) error {
	output, err := v.security(ctx, "delete-generic-password", "-s", keychainService, "-a", account)
	clear(output)
	if err != nil && !missingItem(err) {
		return failure("remove native Keychain master key", err)
	}
	return nil
}

func (v *Vault) readLegacyOrFile(ctx context.Context, root *os.Root) ([]byte, error) {
	key, err := v.readKey(ctx, vaultID(root))
	if errors.Is(err, errKeyMissing) {
		if fileKey, fileErr := readKeyFile(root); !errors.Is(fileErr, fs.ErrNotExist) {
			return fileKey, fileErr
		}
	}
	return key, err
}

func (v *Vault) migrateKey(ctx context.Context, root *os.Root, records []string) ([]byte, error) {
	account := vaultID(root)
	key, err := v.readKey(ctx, account)
	if err != nil {
		return nil, err
	}
	if !opensRecord(root, key, records) {
		v.warnf("vault key stays in the Keychain: it opens no credential record")
		return key, nil
	}
	if err := v.writeKey(ctx, root, key); err != nil {
		v.warnf("vault key stays in the Keychain: %v", err)
		return key, nil
	}
	written, readErr := readKeyFile(root)
	same := readErr == nil && subtle.ConstantTimeCompare(written, key) == 1
	clear(written)
	if !same {
		if err := errors.Join(root.Remove(keyFileName), syncDirectory(root)); err != nil {
			clear(key)
			return nil, failure("remove unverified vault key file", err)
		}
		v.warnf("vault key stays in the Keychain: its key file did not read back")
		return key, nil
	}
	if err := v.deleteLegacyKey(ctx, account); err != nil {
		v.warnf("vault key moved to %s, but its legacy Keychain item remains (%v); remove it with: "+
			"security delete-generic-password -s %q -a %s", keyFileName, err, keychainService, account)
	}
	return key, nil
}

func opensRecord(root *os.Root, key []byte, records []string) bool {
	for _, name := range records {
		f, err := privateFile(root, name, os.O_RDONLY)
		if err != nil {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(f, maxRecordSize+1))
		closeErr := f.Close()
		if err != nil || closeErr != nil || !validEnvelope(data) {
			continue
		}
		if _, err := decodeRecord(key, recordBinding(root, name), data); err == nil {
			return true
		}
	}
	return false
}

func (v *Vault) warnf(format string, args ...any) {
	var line bytes.Buffer
	fmt.Fprintf(&line, "biv-core: "+format+"\n", args...)
	_, _ = v.warn.Write(line.Bytes())
}
