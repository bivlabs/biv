package credentials

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"

	"github.com/bivlabs/biv/core/internal/provider"
)

type Vault struct {
	dir      string
	run      securityRunner
	writeKey func(context.Context, *os.Root, []byte) error
	warn     io.Writer
}

func New(dir string) *Vault {
	v := &Vault{dir: dir, run: runSecurity, warn: os.Stderr}
	v.writeKey = v.writeKeyFile
	return v
}

func (v *Vault) Load(ctx context.Context, name provider.Name, mode provider.AuthMode) (credential provider.Credential, err error) {
	file, err := recordName(name, mode)
	if err != nil {
		return credential, err
	}
	if err := ctx.Err(); err != nil {
		return credential, err
	}
	root, err := v.open(false)
	if errors.Is(err, fs.ErrNotExist) {
		return credential, provider.ErrCredentials
	}
	if err != nil {
		return credential, err
	}
	defer closeInto(&err, root)
	f, err := privateFile(root, file, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return credential, provider.ErrCredentials
	}
	if err != nil {
		return credential, err
	}
	defer closeInto(&err, f)
	data, err := io.ReadAll(io.LimitReader(f, maxRecordSize+1))
	if err != nil {
		return credential, failure("read credential record", err)
	}
	if !validEnvelope(data) {
		return credential, errRecord
	}
	key, err := v.masterKey(ctx, root, false)
	if err != nil {
		return credential, err
	}
	defer clear(key)
	return decodeRecord(key, recordBinding(root, file), data)
}

func (v *Vault) Save(ctx context.Context, name provider.Name, credential provider.Credential) (err error) {
	file, err := recordName(name, credential.Mode)
	if err != nil {
		return err
	}
	plain, err := encodeCredential(credential)
	if err != nil {
		return err
	}
	defer clear(plain)
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err := v.open(true)
	if err != nil {
		return err
	}
	defer closeInto(&err, root)
	lock, err := lockVault(root)
	if err != nil {
		return err
	}
	defer closeInto(&err, lock)
	if _, err := recordExists(root, file); err != nil {
		return err
	}
	key, err := v.masterKey(ctx, root, true)
	if err != nil {
		return err
	}
	defer clear(key)
	aead, err := recordCipher(key)
	if err != nil {
		return err
	}
	data := append([]byte(recordHeader), aead.Seal(nil, nil, plain, recordBinding(root, file))...)
	return replaceRecord(ctx, root, file, data)
}

func (v *Vault) Delete(ctx context.Context, name provider.Name, mode provider.AuthMode) (err error) {
	file, err := recordName(name, mode)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err := v.open(false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer closeInto(&err, root)
	exists, err := recordExists(root, file)
	if err != nil || !exists {
		return err
	}
	lock, err := lockVault(root)
	if err != nil {
		return err
	}
	defer closeInto(&err, lock)
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := root.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return failure("delete credential record", err)
	}
	return syncDirectory(root)
}

func (v *Vault) Configured(name provider.Name, mode provider.AuthMode) (configured bool, err error) {
	file, err := recordName(name, mode)
	if err != nil {
		return false, err
	}
	root, err := v.open(false)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer closeInto(&err, root)
	return recordExists(root, file)
}
