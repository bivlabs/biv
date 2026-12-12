package tools

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/documents"
	"github.com/bivlabs/biv/core/internal/provider"
)

func readText(root *os.Root, path string) (_ string, err error) {
	file, err := root.Open(path)
	if err != nil {
		return "", fmt.Errorf("read workspace file: %w", err)
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	info, err := file.Stat()
	if err != nil {
		return "", fmt.Errorf("inspect workspace file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%w: not a regular file", ErrArguments)
	}
	data, err := io.ReadAll(io.LimitReader(file, (1<<20)+1))
	if err != nil {
		return "", fmt.Errorf("read workspace file content: %w", err)
	}
	if len(data) > 1<<20 || !utf8.Valid(data) || strings.ContainsRune(string(data), 0) {
		return "", fmt.Errorf("%w: file must be UTF-8 text no larger than 1 MiB", ErrArguments)
	}
	return string(data), nil
}

func (e Executor) readFile(ctx context.Context, root *os.Root, callID string, args ReadArguments) (_ string, err error) {
	if args.Ranged() && (args.Pages != nil || args.Images != nil) {
		return "", fmt.Errorf("%w: range cannot be combined with pages or images", ErrArguments)
	}
	data, err := workspaceBytes(root, args.Path, documents.MaxBytes)
	if err != nil {
		return "", err
	}
	if args.Ranged() {
		return readRange(args, data)
	}
	result, err := documents.Read(ctx, data, documents.Request{Name: args.Path, Pages: args.PageSelection(), Images: args.Images != nil && *args.Images})
	if errors.Is(err, documents.ErrRequest) {
		return "", fmt.Errorf("%w: %w", ErrArguments, err)
	}
	if err != nil {
		return "", err
	}
	if len(result.Pictures) == 0 {
		return result.Text, nil
	}
	if e.Pictures == nil {
		return result.Text + "\n[The pictures cannot be attached here.]", nil
	}
	if err := e.Pictures(callID, result.Pictures); err != nil {
		return "", fmt.Errorf("attach pictures: %w", err)
	}
	return result.Text, nil
}

var vendoredDirs = map[string]bool{"node_modules": true, "bower_components": true, "vendor": true, ".venv": true}

type writeArguments = struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type editArguments = struct {
	Path string `json:"path"`
	Old  string `json:"old"`
	New  string `json:"new"`
}

func (e Executor) modify(ctx context.Context, root *os.Root, call provider.ToolCall) (_ string, err error) {
	var path, content string
	var editedSource *string
	switch call.Name {
	case "write_file":
		var args writeArguments
		if err := decode(call.Arguments, &args); err != nil {
			return "", err
		}
		if err := checkWriteScope(root, e.Policy.WriteScope, args.Path); err != nil {
			return "", err
		}
		if e.Replacing != nil {
			if before, err := readText(root, args.Path); err == nil {
				e.Replacing(call.ID, before)
			}
		}
		path, content = args.Path, args.Content
	case "edit_file":
		var args editArguments
		if err := decode(call.Arguments, &args); err != nil {
			return "", err
		}
		if err := checkWriteScope(root, e.Policy.WriteScope, args.Path); err != nil {
			return "", err
		}
		text, err := readText(root, args.Path)
		if err != nil {
			return "", err
		}
		if args.Old == "" || strings.Count(text, args.Old) != 1 {
			return "", fmt.Errorf("%w: old text must occur exactly once", ErrArguments)
		}
		path, content = args.Path, strings.Replace(text, args.Old, args.New, 1)
		editedSource = &text
	default:
		return "", ErrArguments
	}
	if len(content) > 1<<20 {
		return "", fmt.Errorf("%w: file content exceeds 1 MiB", ErrArguments)
	}
	var hooks FileWriteHooks
	if e.FileStarted != nil {
		hooks, err = e.FileStarted(root, call.ID, path, textHash(content))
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
	if call.Name == "write_file" {
		if err := makeParents(root, path); err != nil {
			return "", err
		}
	}
	check := hooks.Check
	if editedSource != nil {
		check = func() error {
			current, err := readText(root, path)
			if err != nil {
				return err
			}
			if current != *editedSource {
				return fmt.Errorf("%w: stale_source: edit target changed after reading", ErrArguments)
			}
			if hooks.Check != nil {
				return hooks.Check()
			}
			return nil
		}
	}
	replaced, err = atomicWrite(root, path, []byte(content), check, replacementFor(ctx))
	if err != nil {
		return "", err
	}
	result, err := json.Marshal(struct {
		Path  string `json:"path"`
		Bytes int    `json:"bytes"`
	}{path, len(content)})
	return string(result), err
}

func makeParents(root *os.Root, path string) error {
	var missing []string
	for dir := filepath.Dir(filepath.Clean(path)); dir != "." && dir != string(filepath.Separator); dir = filepath.Dir(dir) {
		_, err := root.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			missing = append(missing, dir)
			continue
		}
		if err == nil {
			var info fs.FileInfo
			if info, err = root.Stat(dir); err == nil && !info.IsDir() {
				return fmt.Errorf("%w: %q is not a directory", ErrArguments, dir)
			}
		}
		if err != nil {
			return fmt.Errorf("inspect write directory: %w", err)
		}
		break
	}
	for i := len(missing) - 1; i >= 0; i-- {
		err := root.Mkdir(missing[i], 0o755)
		if errors.Is(err, fs.ErrExist) {
			var info fs.FileInfo
			if info, err = root.Lstat(missing[i]); err == nil && !info.IsDir() {
				err = fmt.Errorf("%w: %q is not a directory", ErrArguments, missing[i])
			}
		}
		if err != nil {
			return fmt.Errorf("create write directory: %w", err)
		}
	}
	return nil
}

func atomicWrite(root *os.Root, path string, content []byte, beforeCommit func() error, replacement *Replacement) (renamed bool, err error) {
	mode := fs.FileMode(0644)
	info, statErr := root.Stat(path)
	if statErr == nil {
		if !info.Mode().IsRegular() {
			return false, fmt.Errorf("%w: write target is not a regular file", ErrArguments)
		}
		mode = info.Mode().Perm()
	} else if !errors.Is(statErr, fs.ErrNotExist) {
		return false, fmt.Errorf("inspect write target: %w", statErr)
	}
	temp := filepath.Join(filepath.Dir(path), ".biv-core-"+rand.Text())
	file, err := root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return false, fmt.Errorf("create workspace temporary file: %w", err)
	}
	defer func() {
		if !renamed {
			removeErr := root.Remove(temp)
			if !errors.Is(removeErr, fs.ErrNotExist) {
				err = errors.Join(err, removeErr)
			}
		}
	}()
	_, writeErr := file.Write(content)
	var created FileIdentity
	if replacement != nil && replacement.original == nil && writeErr == nil {
		created, writeErr = createdIdentity(file, content)
	}
	err = errors.Join(writeErr, file.Sync(), file.Close())
	if err != nil {
		return false, fmt.Errorf("write workspace file: %w", err)
	}
	if beforeCommit != nil {
		if err := beforeCommit(); err != nil {
			if replacement != nil && errors.Is(replacement.check(root, path), ErrReplacementChanged) {
				return false, ErrReplacementChanged
			}
			return false, err
		}
	}
	if replacement != nil {
		renamed, err = replacement.publish(root, temp, path, created)
		if err != nil {
			return renamed, err
		}
	} else if err := root.Rename(temp, path); err != nil {
		return false, fmt.Errorf("replace workspace file: %w", err)
	}
	renamed = true
	directory, err := root.Open(filepath.Dir(path))
	if err != nil {
		return true, fmt.Errorf("open modified directory: %w", err)
	}
	return true, errors.Join(directory.Sync(), directory.Close())
}
