package skills

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
	"unicode/utf8"
)

func listRoot(root *os.Root) ([]os.DirEntry, error) {
	file, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	entries, readErr := file.ReadDir(257)
	if errors.Is(readErr, io.EOF) {
		readErr = nil
	}
	if err := errors.Join(readErr, file.Close()); err != nil {
		return nil, err
	}
	if len(entries) > 256 {
		return nil, fmt.Errorf("%w: skill root has more than 256 entries", ErrInvalid)
	}
	return entries, nil
}

func readText(ctx context.Context, root *os.Root, name string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	before, err := file.Stat()
	if err != nil || !before.Mode().IsRegular() || before.Size() > MaxBytes {
		return "", errors.Join(fmt.Errorf("%w: skill text must be regular and at most 64 KiB", ErrInvalid), err, file.Close())
	}
	data, readErr := io.ReadAll(io.LimitReader(file, MaxBytes+1))
	after, statErr := file.Stat()
	current, pathErr := root.Stat(name)
	closeErr := file.Close()
	if err := errors.Join(readErr, statErr, pathErr, closeErr, ctx.Err()); err != nil {
		return "", err
	}
	if len(data) > MaxBytes || !utf8.Valid(data) {
		return "", fmt.Errorf("%w: skill text must be UTF-8 and at most 64 KiB", ErrInvalid)
	}
	if !os.SameFile(before, current) || before.Size() != after.Size() ||
		int64(len(data)) != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return "", ErrConflict
	}
	return string(data), nil
}
