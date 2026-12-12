package credentials

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"syscall"
)

const (
	keyFileName   = "master.key"
	keyFileHeader = "Biv Core\x00\x01"
	keyFileSize   = len(keyFileHeader) + 32
)

var errKeyFile = errors.New("invalid vault key file")

func readKeyFile(root *os.Root) (key []byte, err error) {
	f, err := privateFile(root, keyFileName, os.O_RDONLY)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err != nil {
		return nil, errors.Join(errKeyFile, err)
	}
	defer closeInto(&err, f)
	data := make([]byte, keyFileSize+1)
	defer clear(data)
	n, err := io.ReadFull(f, data)
	if !errors.Is(err, io.ErrUnexpectedEOF) || n != keyFileSize || !bytes.HasPrefix(data, []byte(keyFileHeader)) {
		return nil, errKeyFile
	}
	return bytes.Clone(data[len(keyFileHeader):n]), nil
}

func (v *Vault) writeKeyFile(ctx context.Context, root *os.Root, key []byte) (err error) {
	temp := ".pending-" + rand.Text()
	f, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return failure("create temporary vault key file", err)
	}
	closed, placed := false, false
	defer func() {
		if !closed {
			closeInto(&err, f)
		}
		if !placed {
			err = errors.Join(err, failure("remove temporary vault key file", root.Remove(temp)))
		} else if err != nil {
			err = errors.Join(err, failure("remove unconfirmed vault key file", root.Remove(keyFileName)))
		}
	}()
	data := append([]byte(keyFileHeader), key...)
	defer clear(data)
	if err := f.Chmod(0600); err != nil {
		return failure("set vault key file permissions", err)
	}
	if err := excludeFromBackup(f); err != nil {
		v.warnf("vault key file is not excluded from Time Machine: %v", err)
	}
	if _, err := f.Write(data); err != nil {
		return failure("write vault key file", err)
	}
	if err := f.Sync(); err != nil {
		return failure("sync vault key file", err)
	}
	closed = true
	if err := f.Close(); err != nil {
		return failure("close vault key file", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := placeKeyFile(root, temp); err != nil {
		return err
	}
	placed = true
	return syncDirectory(root)
}

func (v *Vault) masterKey(ctx context.Context, root *os.Root, create bool) (key []byte, err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key, err = readKeyFile(root)
	if !errors.Is(err, fs.ErrNotExist) {
		return key, err
	}
	if create {
		return v.keyWithoutFile(ctx, root, true)
	}
	lock, err := lockVault(root)
	if err != nil {
		return v.readLegacyOrFile(ctx, root)
	}
	defer closeInto(&err, lock)
	return v.keyWithoutFile(ctx, root, false)
}

func (v *Vault) keyWithoutFile(ctx context.Context, root *os.Root, create bool) ([]byte, error) {
	key, err := readKeyFile(root)
	if !errors.Is(err, fs.ErrNotExist) {
		return key, err
	}
	records, err := recordFiles(root)
	if err != nil {
		return nil, err
	}
	if len(records) > 0 {
		return v.migrateKey(ctx, root, records)
	}
	if !create {
		return nil, errKeyMissing
	}
	key = make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, failure("generate vault master key", err)
	}
	if err := v.writeKey(ctx, root, key); err != nil {
		clear(key)
		return nil, err
	}
	return key, nil
}

func recordFiles(root *os.Root) ([]string, error) {
	dir, err := root.Open(".")
	if err != nil {
		return nil, failure("inspect vault records", err)
	}
	entries, readErr := dir.ReadDir(-1)
	if err := errors.Join(readErr, dir.Close()); err != nil {
		return nil, failure("inspect vault records", err)
	}
	var records []string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".credential") {
			records = append(records, entry.Name())
		}
	}
	return records, nil
}
