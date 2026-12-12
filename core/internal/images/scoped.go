package images

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const maxScopeWorkspace = 4096

func (s *Store) PutScoped(ctx context.Context, workspace, name string, data []byte) (ref Ref, err error) {
	if err = ctx.Err(); err != nil {
		return Ref{}, err
	}
	if err = validateScopeWorkspace(workspace); err != nil {
		return Ref{}, err
	}
	ref, err = Inspect(data)
	if err != nil {
		return Ref{}, err
	}
	ref.Name = name
	if err = ref.Validate(); err != nil {
		return Ref{}, err
	}
	root, err := s.scopeRoot()
	if err != nil {
		return Ref{}, err
	}
	defer func() {
		err = errors.Join(err, root.Close())
		if err != nil {
			ref = Ref{}
		}
	}()
	if err = persistScopeFile(ctx, root, ref.ID+".image", data); err != nil {
		return Ref{}, err
	}
	claimName, claim := scopeClaim(workspace, ref.ID)
	if err = persistScopeFile(ctx, root, claimName, claim); err != nil {
		return Ref{}, err
	}
	return ref, nil
}

func (s *Store) Owns(ctx context.Context, workspace, id string) (owned bool, err error) {
	if err = ctx.Err(); err != nil {
		return false, err
	}
	if !ValidID(id) {
		return false, ErrInvalid
	}
	if err = validateScopeWorkspace(workspace); err != nil {
		return false, err
	}
	root, err := s.scopeRoot()
	if err != nil {
		return false, err
	}
	defer func() {
		err = errors.Join(err, root.Close())
		if err != nil {
			owned = false
		}
	}()
	name, expected := scopeClaim(workspace, id)
	claim, err := readScopeFile(ctx, root, name, len(expected))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !bytes.Equal(claim, expected) {
		return false, ErrCorrupt
	}
	data, err := readScopeFile(ctx, root, id+".image", MaxBytes)
	if err != nil {
		return false, errors.Join(ErrCorrupt, err)
	}
	ref, err := Inspect(data)
	if err != nil || ref.ID != id {
		return false, errors.Join(ErrCorrupt, err)
	}
	if err = ctx.Err(); err != nil {
		return false, err
	}
	return true, nil
}

func validateScopeWorkspace(workspace string) error {
	if len(workspace) == 0 || len(workspace) > maxScopeWorkspace ||
		!filepath.IsAbs(workspace) || filepath.Clean(workspace) != workspace ||
		strings.ContainsRune(workspace, 0) {
		return ErrInvalid
	}
	canonical, err := filepath.EvalSymlinks(workspace)
	if err != nil || canonical != workspace {
		return errors.Join(ErrInvalid, err)
	}
	info, err := os.Lstat(workspace)
	if err != nil || !info.IsDir() {
		return errors.Join(ErrInvalid, err)
	}
	return nil
}

func scopeClaim(workspace, id string) (string, []byte) {
	name := fmt.Sprintf("%x-%s.scope", sha256.Sum256([]byte(workspace)), id)
	return name, []byte("biv-core-image-scope-v1\n" + workspace + "\n" + id + "\n")
}

func scopePrivate(info os.FileInfo, directory bool) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Geteuid()) && info.Mode().Perm()&0077 == 0 &&
		info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) == 0 &&
		((directory && info.IsDir()) || (!directory && info.Mode().IsRegular() && stat.Nlink <= 1))
}

func (s *Store) scopeRoot() (*os.Root, error) {
	info, err := os.Lstat(s.directory)
	if err != nil {
		return nil, err
	}
	if !scopePrivate(info, true) {
		return nil, ErrCorrupt
	}
	root, err := os.OpenRoot(s.directory)
	if err != nil {
		return nil, err
	}
	opened, err := root.Stat(".")
	if err == nil && (!scopePrivate(opened, true) || !os.SameFile(info, opened)) {
		err = ErrCorrupt
	}
	if err != nil {
		return nil, errors.Join(err, root.Close())
	}
	return root, nil
}

func readScopeFile(ctx context.Context, root *os.Root, name string, limit int) (data []byte, err error) {
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	entry, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !scopePrivate(entry, false) || entry.Size() > int64(limit) {
		return nil, ErrCorrupt
	}
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer func() {
		err = errors.Join(err, file.Close())
		if err != nil {
			data = nil
		}
	}()
	opened, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !scopePrivate(opened, false) || opened.Size() > int64(limit) {
		return nil, ErrCorrupt
	}
	data, err = io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, ErrCorrupt
	}
	return data, ctx.Err()
}

func persistScopeFile(ctx context.Context, root *os.Root, name string, data []byte) (err error) {
	existing, err := readScopeFile(ctx, root, name, len(data))
	if err == nil {
		if !bytes.Equal(existing, data) {
			return ErrCorrupt
		}
		return syncScopeDirectory(root)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	temp := ".scope-" + rand.Text()
	file, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() {
		if removeErr := root.Remove(temp); !errors.Is(removeErr, os.ErrNotExist) {
			err = errors.Join(err, removeErr)
		}
	}()
	_, writeErr := file.Write(data)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err = errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = root.Rename(temp, name); err != nil {
		return err
	}
	return syncScopeDirectory(root)
}

func syncScopeDirectory(root *os.Root) error {
	directory, err := root.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}
