package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"
)

type TextChange struct {
	Path         string `json:"path"`
	BeforeSHA256 string `json:"before_sha256"`
	AfterSHA256  string `json:"after_sha256"`
	Text         string `json:"text"`
}

type TextChangeResult struct {
	Path   string `json:"path"`
	State  string `json:"state"`
	SHA256 string `json:"sha256,omitempty"`
	Error  string `json:"error,omitempty"`
}

func textHash(text string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
}

func currentText(root *os.Root, path string) (_ string, err error) {
	info, err := root.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.Join(fmt.Errorf("%w: edit target must be an existing regular file", ErrArguments), err)
	}
	file, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	info, err = file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.Join(ErrArguments, err)
	}
	data, err := io.ReadAll(io.LimitReader(file, (1<<20)+1))
	if err != nil {
		return "", err
	}
	if len(data) > 1<<20 || !utf8.Valid(data) || strings.ContainsRune(string(data), 0) {
		return "", fmt.Errorf("%w: edit target must be UTF-8 text of at most 1 MiB", ErrArguments)
	}
	return string(data), nil
}

func (e Executor) ApplyTextChanges(ctx context.Context, callID string, changes []TextChange) (_ []TextChangeResult, err error) {
	if !e.Policy.Write {
		return nil, ErrPermission
	}
	if len(changes) == 0 || len(changes) > 32 {
		return nil, fmt.Errorf("%w: require 1..32 selected text files", ErrArguments)
	}
	seen, total := map[string]bool{}, 0
	for _, change := range changes {
		before, beforeErr := hex.DecodeString(change.BeforeSHA256)
		if !filepath.IsLocal(change.Path) || filepath.Clean(change.Path) != change.Path || change.Path == "." ||
			!utf8.ValidString(change.Path) || strings.ContainsRune(change.Path, 0) || seen[change.Path] ||
			beforeErr != nil || len(before) != 32 || change.AfterSHA256 != textHash(change.Text) ||
			len(change.Text) > 1<<20 || !utf8.ValidString(change.Text) || strings.ContainsRune(change.Text, 0) {
			return nil, fmt.Errorf("%w: invalid selected file, content or hash", ErrArguments)
		}
		if err := e.refuseProtected(change.Path); err != nil {
			return nil, err
		}
		seen[change.Path] = true
		total += len(change.Text)
	}
	if total > 4<<20 {
		return nil, fmt.Errorf("%w: selected text exceeds 4 MiB", ErrArguments)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(e.Workspace)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	rootInfo, err := root.Stat(".")
	if err != nil {
		return nil, err
	}
	check := func(change TextChange) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		current, err := os.Stat(e.Workspace)
		if err != nil || !os.SameFile(rootInfo, current) {
			return errors.Join(fmt.Errorf("%w: workspace identity changed", ErrArguments), err)
		}
		text, err := currentText(root, change.Path)
		if err != nil {
			return err
		}
		if textHash(text) != change.BeforeSHA256 {
			return fmt.Errorf("%w: file %s changed after the selected preview", ErrArguments, change.Path)
		}
		return nil
	}
	for _, change := range changes {
		if err := errors.Join(checkWriteScope(root, e.Policy.WriteScope, change.Path), check(change)); err != nil {
			return nil, err
		}
	}
	results := make([]TextChangeResult, len(changes))
	for i, change := range changes {
		results[i] = TextChangeResult{Path: change.Path, State: "not_started"}
	}
	for i, change := range changes {
		var hooks FileWriteHooks
		if e.FileStarted != nil {
			if hooks, err = e.FileStarted(root, callID, change.Path, change.AfterSHA256); err != nil {
				results[i].State, results[i].Error = "rejected", err.Error()
				return results, err
			}
		}
		current := func() error {
			if err := check(change); err != nil || hooks.Check == nil {
				return err
			}
			return hooks.Check()
		}
		finish := func(replaced bool, err error) error {
			if hooks.Finish == nil {
				return err
			}
			return errors.Join(err, hooks.Finish(replaced, err))
		}
		if err := current(); err != nil {
			results[i].State, results[i].Error = "rejected", err.Error()
			return results, finish(false, err)
		}
		replaced, err := atomicWrite(root, change.Path, []byte(change.Text), current, nil)
		if err = finish(replaced, err); err != nil {
			results[i].State, results[i].Error = "unverified", err.Error()
			if text, readErr := currentText(root, change.Path); readErr == nil {
				results[i].SHA256 = textHash(text)
			}
			return results, err
		}
		results[i].State, results[i].SHA256 = "applied", change.AfterSHA256
	}
	return results, nil
}
