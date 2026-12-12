package tools

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

type GeneratedFile struct {
	CallID string
	Path   string
	Data   []byte `json:"-"`
}

func (e Executor) GeneratedDirectory(ctx context.Context) (_ string, err error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !e.Policy.Write {
		return "", ErrPermission
	}
	root, err := os.OpenRoot(e.Workspace)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	scope := e.Policy.WriteScope
	if scope == nil {
		scope = []string{"."}
	}
	for _, base := range scope {
		info, err := root.Lstat(base)
		if err != nil || !info.IsDir() {
			continue
		}
		path := filepath.Join(base, "generated-images")
		if err := checkWriteScope(root, scope, filepath.Join(path, "image.png")); err != nil {
			continue
		}
		info, err = root.Lstat(path)
		if errors.Is(err, os.ErrNotExist) || err == nil && info.IsDir() {
			return filepath.ToSlash(path), nil
		}
	}
	return "", fmt.Errorf("%w: no existing granted directory can hold generated images", ErrPermission)
}

func (e Executor) CreateFile(ctx context.Context, output GeneratedFile) (published bool, err error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if !e.Policy.Write {
		return false, ErrPermission
	}
	root, err := os.OpenRoot(e.Workspace)
	if err != nil {
		return false, err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	scope := e.Policy.WriteScope
	if scope == nil {
		scope = []string{"."}
	}
	if err := checkWriteScope(root, scope, output.Path); err != nil {
		return false, err
	}
	if _, err := root.Lstat(output.Path); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			err = os.ErrExist
		}
		return false, fmt.Errorf("create generated file: %w", err)
	}
	var hooks FileWriteHooks
	if e.FileStarted != nil {
		hooks, err = e.FileStarted(root, output.CallID, output.Path, fmt.Sprintf("%x", sha256.Sum256(output.Data)))
		if err != nil {
			return false, err
		}
	}
	defer func() {
		if hooks.Finish != nil {
			err = errors.Join(err, hooks.Finish(published, err))
		}
	}()
	if err := makeParents(root, output.Path); err != nil {
		return false, err
	}
	temp := filepath.Join(filepath.Dir(output.Path), ".biv-core-"+rand.Text())
	file, err := root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return false, err
	}
	defer func() {
		if removeErr := root.Remove(temp); !errors.Is(removeErr, os.ErrNotExist) {
			err = errors.Join(err, removeErr)
		}
	}()
	_, writeErr := file.Write(output.Data)
	var created FileIdentity
	if writeErr == nil && e.CreationDir != "" {
		created, writeErr = createdIdentity(file, output.Data)
	}
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := checkWriteScope(root, scope, output.Path); err != nil {
		return false, err
	}
	if hooks.Check != nil {
		if err := hooks.Check(); err != nil {
			return false, err
		}
	}
	if err := root.Link(temp, output.Path); err != nil {
		return false, fmt.Errorf("publish generated file without replacement: %w", err)
	}
	published = true
	if err := e.recordCreation(output.Path, created); err != nil {
		return true, err
	}
	if err := root.Remove(temp); err != nil {
		return true, err
	}
	directory, err := root.Open(filepath.Dir(output.Path))
	if err != nil {
		return true, err
	}
	return true, errors.Join(directory.Sync(), directory.Close())
}
