package skills

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

//go:embed */SKILL.md
var pack embed.FS

func Names() []string {
	entries, _ := fs.ReadDir(pack, ".")
	var names []string
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	slices.Sort(names)
	return names
}

func files() []string {
	var out []string
	_ = fs.WalkDir(pack, ".", func(name string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			out = append(out, name)
		}
		return err
	})
	slices.Sort(out)
	return out
}

func Digest() string {
	hash := sha256.New()
	for _, name := range files() {
		data, _ := pack.ReadFile(name)
		hash.Write([]byte(name))
		hash.Write([]byte{0})
		hash.Write(data)
		hash.Write([]byte{0})
	}
	return hex.EncodeToString(hash.Sum(nil))[:16]
}

func Unpack(dir string) (string, error) {
	target := filepath.Join(dir, Digest())
	if matches(target) {
		return target, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	staging, err := os.MkdirTemp(dir, ".pack-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(staging)
	for _, name := range files() {
		data, _ := pack.ReadFile(name)
		at := filepath.Join(staging, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(at, data, 0o644); err != nil {
			return "", err
		}
	}
	if err := os.Chmod(staging, 0o755); err != nil {
		return "", err
	}
	if err := os.RemoveAll(target); err != nil {
		return "", err
	}
	if err := os.Rename(staging, target); err != nil && !matches(target) {
		return "", err
	}
	return target, nil
}

func matches(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if !slices.Equal(names, Names()) {
		return false
	}
	for _, name := range files() {
		want, _ := pack.ReadFile(name)
		got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil || !bytes.Equal(got, want) {
			return false
		}
	}
	return true
}

func Only(dir string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	names := Names()
	count := 0
	for _, entry := range entries {
		if !entry.IsDir() || !slices.Contains(names, entry.Name()) {
			return false, nil
		}
		count++
	}
	if count == 0 {
		return false, errors.New("the folder holds no skills")
	}
	return true, nil
}
