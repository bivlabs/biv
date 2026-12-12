package desktop

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

func PrivateDir(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("helper directory must be private: %s", path)
	}
	return nil
}

func bindSocket(path string) (net.Listener, error) {
	info, err := os.Lstat(path)
	switch {
	case err == nil && info.Mode()&os.ModeSocket != 0:
		peer, dialErr := net.DialTimeout("unix", path, time.Second)
		if dialErr == nil {
			return nil, errors.Join(errors.New("helper socket is in use"), peer.Close())
		}
		if !errors.Is(dialErr, syscall.ECONNREFUSED) {
			return nil, dialErr
		}
		current, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		if !os.SameFile(info, current) {
			return nil, errors.New("helper socket changed before bind")
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	case err == nil:
		return nil, errors.New("helper socket path occupied by a non-socket")
	case !errors.Is(err, os.ErrNotExist):
		return nil, err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0600); err != nil {
		return nil, errors.Join(err, l.Close())
	}
	return l, nil
}

func publishToken(dir string) (string, error) {
	var secret [32]byte
	rand.Read(secret[:])
	token := hex.EncodeToString(secret[:])
	file, err := os.CreateTemp(dir, ".token-")
	if err != nil {
		return "", err
	}
	defer os.Remove(file.Name())
	_, err = file.WriteString(token)
	if err := errors.Join(err, file.Close()); err != nil {
		return "", err
	}
	return token, os.Rename(file.Name(), filepath.Join(dir, "token"))
}

func authentic(token, presented string) bool {
	return subtle.ConstantTimeCompare([]byte(token), []byte(presented)) == 1
}
