package policy

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const MaxExecutableBytes = 64 << 20

var (
	ErrInvalid = errors.New("invalid policy artifact")
	ErrChanged = errors.New("policy artifact is missing or changed")
)

type Artifact struct {
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

type Selection struct {
	SHA256 string   `json:"sha256"`
	Args   []string `json:"args"`
}

func (s Selection) Validate() error {
	digest, err := hex.DecodeString(s.SHA256)
	if err != nil || len(digest) != sha256.Size || s.SHA256 != strings.ToLower(s.SHA256) || len(s.Args) > 16 {
		return ErrInvalid
	}
	for _, arg := range s.Args {
		if len(arg) > 1024 || !utf8.ValidString(arg) || strings.ContainsRune(arg, 0) {
			return ErrInvalid
		}
	}
	return nil
}

type Registry struct{ directory string }

func Open(directory string) (*Registry, error) {
	if !filepath.IsAbs(directory) {
		return nil, ErrInvalid
	}
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(directory)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.Join(ErrInvalid, err)
	}
	return &Registry{directory: directory}, nil
}

func (r *Registry) Install(source string) (_ Artifact, err error) {
	if !filepath.IsAbs(source) {
		return Artifact{}, ErrInvalid
	}
	input, err := os.Open(source)
	if err != nil {
		return Artifact{}, err
	}
	defer func() { err = errors.Join(err, input.Close()) }()
	info, err := input.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 ||
		info.Size() < 1 || info.Size() > MaxExecutableBytes {
		return Artifact{}, errors.Join(ErrInvalid, err)
	}
	file, err := os.CreateTemp(r.directory, ".install-*")
	if err != nil {
		return Artifact{}, err
	}
	defer func() {
		if removeErr := os.Remove(file.Name()); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			err = errors.Join(err, removeErr)
		}
	}()
	hash := sha256.New()
	size, copyErr := io.Copy(io.MultiWriter(file, hash), io.LimitReader(input, MaxExecutableBytes+1))
	if copyErr != nil || size < 1 || size > MaxExecutableBytes {
		return Artifact{}, errors.Join(ErrInvalid, copyErr, file.Close())
	}
	if err := errors.Join(file.Chmod(0500), file.Sync(), file.Close()); err != nil {
		return Artifact{}, err
	}
	artifact := Artifact{SHA256: hex.EncodeToString(hash.Sum(nil)), Bytes: size}
	target := filepath.Join(r.directory, artifact.SHA256)
	if err := os.Link(file.Name(), target); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return Artifact{}, err
		}
		return r.Get(artifact.SHA256)
	}
	parent, err := os.Open(r.directory)
	if err != nil {
		return Artifact{}, err
	}
	if err := errors.Join(parent.Sync(), parent.Close()); err != nil {
		return Artifact{}, err
	}
	return artifact, nil
}

func (r *Registry) Get(digest string) (Artifact, error) {
	if err := (Selection{SHA256: digest}).Validate(); err != nil {
		return Artifact{}, err
	}
	path := filepath.Join(r.directory, digest)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0500 ||
		info.Size() < 1 || info.Size() > MaxExecutableBytes {
		return Artifact{}, errors.Join(ErrChanged, err)
	}
	file, err := os.Open(path)
	if err != nil {
		return Artifact{}, errors.Join(ErrChanged, err)
	}
	hash := sha256.New()
	size, readErr := io.Copy(hash, io.LimitReader(file, MaxExecutableBytes+1))
	if err := errors.Join(readErr, file.Close()); err != nil {
		return Artifact{}, err
	}
	if size != info.Size() || fmt.Sprintf("%x", hash.Sum(nil)) != digest {
		return Artifact{}, ErrChanged
	}
	return Artifact{SHA256: digest, Bytes: size}, nil
}

func (r *Registry) List() ([]Artifact, error) {
	entries, err := os.ReadDir(r.directory)
	if err != nil {
		return nil, err
	}
	artifacts := []Artifact{}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		artifact, err := r.Get(entry.Name())
		if err != nil {
			return nil, err
		}
		artifacts = append(artifacts, artifact)
	}
	return artifacts, nil
}
