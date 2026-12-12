package evidence

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
)

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (s *scan) open(name string, info os.FileInfo) (*os.File, error) {
	flags := os.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	if info.IsDir() {
		flags |= syscall.O_DIRECTORY
	}
	file, err := s.root.OpenFile(name, flags, 0)
	if err != nil {
		return nil, err
	}
	actual, statErr := file.Stat()
	_, pathErr := s.inspect(name)
	if statErr != nil || pathErr != nil || !sameNode(info, actual) {
		return nil, errors.Join(ErrUnstable, statErr, pathErr, file.Close())
	}
	return file, nil
}

func (s *scan) readFile(name string, info os.FileInfo) (data []byte, err error) {
	if info.Size() > MaxFileBytes || info.Size() > MaxTotalBytes-s.total {
		return nil, fmt.Errorf("%w: file or aggregate byte budget", ErrLimit)
	}
	file, err := s.open(name, info)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	limit := min(int64(MaxFileBytes), MaxTotalBytes-s.total)
	data, err = io.ReadAll(io.LimitReader(contextReader{s.ctx, file}, limit+1))
	s.total += int64(len(data))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w: file grew past byte budget", ErrLimit)
	}
	after, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !sameNode(info, after) || int64(len(data)) != info.Size() {
		return nil, ErrUnstable
	}
	if _, err := s.inspect(name); err != nil {
		return nil, err
	}
	return data, nil
}

type contextReader struct {
	ctx  context.Context
	file *os.File
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.file.Read(p)
}
