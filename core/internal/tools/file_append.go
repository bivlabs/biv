package tools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/provider"
)

func fileBytes(root *os.Root, path string) ([]byte, bool, error) {
	info, err := root.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() {
		return nil, false, fmt.Errorf("%w: target must be a regular file, not a link or directory", ErrArguments)
	}
	data, err := workspaceBytes(root, path, 1<<20)
	return data, true, err
}

func (e Executor) FileVersion(ctx context.Context, path string) (bool, string, error) {
	if err := ctx.Err(); err != nil {
		return false, "", err
	}
	if !filepath.IsLocal(path) || filepath.Clean(path) != path || path == "." {
		return false, "", ErrArguments
	}
	if err := e.refuseProtected(path); err != nil {
		return false, "", err
	}
	root, err := os.OpenRoot(e.Workspace)
	if err != nil {
		return false, "", err
	}
	defer root.Close()
	data, exists, err := fileBytes(root, path)
	if err != nil || !exists {
		return exists, "", err
	}
	return true, fmt.Sprintf("%x", sha256.Sum256(data)), ctx.Err()
}

type appendArguments = struct {
	Path     string          `json:"path"`
	Content  *string         `json:"content"`
	Expected json.RawMessage `json:"expected_sha256"`
	Restore  bool            `json:"restore_baseline"`
}

func (e Executor) appendFile(ctx context.Context, root *os.Root, call provider.ToolCall) (_ string, err error) {
	var args appendArguments
	if err := decode(call.Arguments, &args); err != nil {
		return "", err
	}
	if !filepath.IsLocal(args.Path) || filepath.Clean(args.Path) != args.Path || args.Path == "." ||
		!utf8.ValidString(args.Path) || strings.ContainsRune(args.Path, 0) || args.Content == nil ||
		len(*args.Content) > 1<<20 || !utf8.ValidString(*args.Content) || strings.ContainsRune(*args.Content, 0) ||
		len(args.Expected) == 0 {
		return "", fmt.Errorf("%w: append requires a local file, UTF-8 suffix and observed source hash", ErrArguments)
	}
	var expected *string
	if err := json.Unmarshal(args.Expected, &expected); err != nil {
		return "", ErrArguments
	}
	if expected == nil {
		if !args.Restore {
			return "", fmt.Errorf("%w: ordinary append requires an existing source", ErrArguments)
		}
	} else if digest, err := hex.DecodeString(*expected); err != nil || len(digest) != 32 || *expected != strings.ToLower(*expected) {
		return "", fmt.Errorf("%w: expected_sha256 must be a lowercase SHA-256", ErrArguments)
	}
	if err := checkWriteScope(root, e.Policy.WriteScope, args.Path); err != nil {
		return "", err
	}
	rootInfo, err := root.Stat(".")
	if err != nil {
		return "", err
	}
	check := func() ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		currentRoot, err := os.Stat(e.Workspace)
		if err != nil || !os.SameFile(rootInfo, currentRoot) {
			return nil, errors.Join(fmt.Errorf("%w: workspace identity changed", ErrArguments), err)
		}
		if err := checkWriteScope(root, e.Policy.WriteScope, args.Path); err != nil {
			return nil, err
		}
		current, exists, err := fileBytes(root, args.Path)
		if err != nil {
			return nil, err
		}
		if expected == nil && exists || expected != nil && (!exists || fmt.Sprintf("%x", sha256.Sum256(current)) != *expected) {
			return nil, fmt.Errorf("%w: stale_source: target changed after observation", ErrArguments)
		}
		return current, nil
	}
	current, err := check()
	if err != nil {
		return "", err
	}
	base := current
	var source json.RawMessage
	if args.Restore {
		if e.BaselineFile == nil {
			return "", fmt.Errorf("%w: content_not_retained: no fixed baseline", ErrArguments)
		}
		base, source, err = e.BaselineFile(ctx, args.Path)
		if err != nil {
			return "", err
		}
	}
	if len(base)+len(*args.Content) > 1<<20 ||
		*args.Content != "" && (!utf8.Valid(base) || bytes.ContainsRune(base, 0)) {
		return "", fmt.Errorf("%w: append requires UTF-8 base text and a result within 1 MiB", ErrArguments)
	}
	content := append(bytes.Clone(base), []byte(*args.Content)...)
	if e.Replacing != nil && current != nil && utf8.Valid(current) && !bytes.ContainsRune(current, 0) {
		e.Replacing(call.ID, string(current))
	}
	var hooks FileWriteHooks
	if e.FileStarted != nil {
		hooks, err = e.FileStarted(root, call.ID, args.Path, fmt.Sprintf("%x", sha256.Sum256(content)))
		if err != nil {
			return "", err
		}
	}
	replaced := false
	defer func() {
		if hooks.Finish != nil {
			err = errors.Join(err, hooks.Finish(replaced, err))
		}
	}()
	replaced, err = atomicWrite(root, args.Path, content, func() error {
		if _, err := check(); err != nil {
			return err
		}
		if args.Restore {
			original, ref, err := e.BaselineFile(ctx, args.Path)
			if err != nil {
				return err
			}
			if !bytes.Equal(original, base) || !bytes.Equal(ref, source) {
				return fmt.Errorf("%w: retained baseline changed before restoration", ErrArguments)
			}
		}
		if hooks.Check != nil {
			return hooks.Check()
		}
		return nil
	}, replacementFor(ctx))
	if err != nil {
		return "", err
	}
	result, err := json.Marshal(struct {
		Path   string          `json:"path"`
		Before *string         `json:"before_sha256"`
		SHA256 string          `json:"sha256"`
		Bytes  int             `json:"bytes"`
		Source json.RawMessage `json:"source_ref,omitempty"`
	}{args.Path, expected, fmt.Sprintf("%x", sha256.Sum256(content)), len(content), source})
	return string(result), err
}
