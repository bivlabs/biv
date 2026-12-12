package images

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

type Store struct {
	directory string
}

func Open(directory string) (*Store, error) {
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(directory)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("%w: image directory must be private", ErrInvalid)
	}
	return &Store{directory: directory}, nil
}

func (s *Store) Get(ctx context.Context, id string) (_ Ref, _ []byte, err error) {
	if err := ctx.Err(); err != nil {
		return Ref{}, nil, err
	}
	if !ValidID(id) {
		return Ref{}, nil, ErrInvalid
	}
	path := filepath.Join(s.directory, id+".image")
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return Ref{}, nil, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	if err != nil {
		return Ref{}, nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > MaxBytes {
		return Ref{}, nil, ErrCorrupt
	}
	file, err := os.Open(path)
	if err != nil {
		return Ref{}, nil, err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	data, err := io.ReadAll(io.LimitReader(file, MaxBytes+1))
	if err != nil {
		return Ref{}, nil, err
	}
	if err := ctx.Err(); err != nil {
		return Ref{}, nil, err
	}
	if len(data) > MaxBytes || fmt.Sprintf("%x", sha256.Sum256(data)) != id {
		return Ref{}, nil, ErrCorrupt
	}
	ref, err := Inspect(data)
	if err != nil {
		return Ref{}, nil, errors.Join(ErrCorrupt, err)
	}
	return ref, data, nil
}

func (s *Store) Put(ctx context.Context, name string, data []byte) (Ref, error) {
	if err := ctx.Err(); err != nil {
		return Ref{}, err
	}
	ref, err := Inspect(data)
	if err != nil {
		return Ref{}, err
	}
	ref.Name = name
	if err := ref.Validate(); err != nil {
		return Ref{}, err
	}
	if _, _, err := s.Get(ctx, ref.ID); err == nil {
		return ref, nil
	} else if !errors.Is(err, ErrNotFound) {
		return Ref{}, err
	}
	if err := ctx.Err(); err != nil {
		return Ref{}, err
	}
	if err := s.write(ref.ID, data); err != nil {
		return Ref{}, err
	}
	return ref, nil
}

func (s *Store) write(id string, data []byte) (err error) {
	file, err := os.CreateTemp(s.directory, ".image-")
	if err != nil {
		return err
	}
	temp := file.Name()
	defer func() {
		if removeErr := os.Remove(temp); !errors.Is(removeErr, os.ErrNotExist) {
			err = errors.Join(err, removeErr)
		}
	}()
	_, writeErr := file.Write(data)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	if err := os.Rename(temp, filepath.Join(s.directory, id+".image")); err != nil {
		return err
	}
	directory, err := os.Open(s.directory)
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}
