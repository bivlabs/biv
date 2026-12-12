package tools

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/bivlabs/biv/core/internal/provider"
)

const ReplaceFileClass = "protected_file_replace"

var ErrReplacementChanged = errors.New("replacement target changed")

type Replacement struct {
	ex       Executor
	path     string
	original *FileIdentity
	Ordinary bool
}

type replacementKey struct{}

func (r *Replacement) Bind(ctx context.Context) context.Context {
	return context.WithValue(ctx, replacementKey{}, r)
}

func replacementFor(ctx context.Context) *Replacement {
	r, _ := ctx.Value(replacementKey{}).(*Replacement)
	return r
}

func fileIdentity(info os.FileInfo) FileIdentity {
	st := info.Sys().(*syscall.Stat_t)
	return FileIdentity{FileObject: FileObject{uint64(st.Dev), st.Ino}, Size: info.Size(), MtimeNS: info.ModTime().UnixNano()}
}

func replacementIdentity(root *os.Root, path string) (*FileIdentity, error) {
	f, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, ErrArguments
	}
	id := fileIdentity(info)
	hash := sha256.New()
	if _, err := io.CopyN(hash, f, id.Size); err != nil {
		return nil, err
	}
	after, err := root.Lstat(path)
	if err != nil || fileIdentity(after) != id {
		return nil, errors.Join(ErrReplacementChanged, err)
	}
	copy(id.SHA256[:], hash.Sum(nil))
	return &id, nil
}

func (e Executor) PrepareReplacement(call provider.ToolCall) (*Replacement, error) {
	var path string
	switch call.Name {
	case "write_file":
		var a writeArguments
		if err := decode(call.Arguments, &a); err != nil {
			return nil, err
		}
		path = a.Path
	case "append_file":
		var a appendArguments
		if err := decode(call.Arguments, &a); err != nil || !a.Restore {
			return nil, err
		}
		path = a.Path
	default:
		return nil, nil
	}
	parts := strings.Split(filepath.ToSlash(path), "/")
	if !filepath.IsLocal(path) || slices.Contains(parts, "..") || parts[len(parts)-1] == "" || parts[len(parts)-1] == "." {
		return nil, ErrArguments
	}
	if err := e.refuseProtected(path); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(e.Workspace)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err := checkWriteScope(root, e.Policy.WriteScope, path); err != nil {
		return nil, err
	}
	id, err := replacementIdentity(root, path)
	if err != nil {
		return nil, err
	}
	return &Replacement{ex: e, path: path, original: id, Ordinary: id == nil || e.ownsFile(path, *id)}, nil
}

func (r *Replacement) Confirmation() (Action, string) {
	image, _ := json.Marshal(r.original)
	return Action{Class: ReplaceFileClass, Summary: "Replace the entire file", Targets: []ActionTarget{{Kind: "path", Value: r.path}}},
		fmt.Sprintf("%x", sha256.Sum256(image))
}

func (r *Replacement) check(root *os.Root, path string) error {
	id, err := replacementIdentity(root, path)
	if err != nil {
		return err
	}
	if (id == nil) != (r.original == nil) || id != nil && *id != *r.original {
		return ErrReplacementChanged
	}
	return nil
}

func (r *Replacement) Recheck() error {
	root, err := os.OpenRoot(r.ex.Workspace)
	if err != nil {
		return err
	}
	defer root.Close()
	return r.check(root, r.path)
}

func (r *Replacement) publish(root *os.Root, temp, path string, created FileIdentity) (bool, error) {
	if path != r.path {
		return false, ErrPermission
	}
	dir, err := root.OpenRoot(filepath.Dir(path))
	if err != nil {
		return false, err
	}
	defer dir.Close()
	name := filepath.Base(path)
	link := func() error { return dir.Link(filepath.Base(temp), name) }
	if r.original == nil {
		if err := link(); err != nil {
			if errors.Is(err, os.ErrExist) {
				return false, ErrReplacementChanged
			}
			return false, err
		}
		return true, errors.Join(dir.Remove(filepath.Base(temp)), r.ex.recordCreation(path, created))
	}
	stage := ".biv-replace-" + rand.Text()
	if err := dir.Mkdir(stage, 0700); err != nil {
		return false, err
	}
	old := filepath.Join(stage, "original")
	if err := dir.Rename(name, old); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			err = ErrReplacementChanged
		}
		return false, errors.Join(err, dir.Remove(stage))
	}
	err = r.check(dir, old)
	if err == nil {
		err = link()
	}
	if err != nil {
		if restore := dir.Link(old, name); restore != nil {
			return false, fmt.Errorf("original file remains at %q: %v; restore: %w", filepath.Join(filepath.Dir(path), old), err, restore)
		}
		return false, errors.Join(err, dir.Remove(old), dir.Remove(stage))
	}
	return true, errors.Join(dir.Remove(old), dir.Remove(stage), dir.Remove(filepath.Base(temp)))
}
