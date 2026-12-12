package desktop

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/bivlabs/biv/core/internal/images"
)

func consumeShot(ctx context.Context, dir string, shot Shot, put PutImage) (_ images.Ref, err error) {
	name := filepath.Base(shot.Path)
	if !filepath.IsLocal(name) || shot.Path != "shots/"+name || !strings.HasSuffix(name, ".png") {
		return images.Ref{}, errors.New("expected shots/<name>.png")
	}
	dir = filepath.Join(dir, "shots")
	entry, err := os.Lstat(dir)
	if err != nil {
		return images.Ref{}, err
	}
	if !entry.IsDir() || entry.Mode().Perm()&0077 != 0 {
		return images.Ref{}, errors.New("expected private shots directory")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return images.Ref{}, err
	}
	defer root.Close()
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(entry, opened) {
		return images.Ref{}, errors.New("shots directory changed before open")
	}
	entry, err = root.Lstat(name)
	if err != nil {
		return images.Ref{}, err
	}
	if !entry.Mode().IsRegular() {
		return images.Ref{}, errors.New("expected regular screenshot file")
	}
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return images.Ref{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return images.Ref{}, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !os.SameFile(entry, info) || info.Mode().Perm() != 0600 || !ok || stat.Nlink != 1 {
		return images.Ref{}, errors.New("expected private screenshot file with no aliases")
	}
	claim := ".receiving-" + rand.Text()
	if err := root.Rename(name, claim); err != nil {
		return images.Ref{}, err
	}
	defer func() { err = errors.Join(err, root.Remove(claim)) }()
	current, err := root.Lstat(claim)
	if err != nil || !os.SameFile(info, current) {
		return images.Ref{}, errors.New("screenshot changed before handoff")
	}
	if shot.Size <= 0 || shot.Size > images.MaxBytes || info.Size() != shot.Size {
		return images.Ref{}, errors.New("invalid screenshot size")
	}
	data, err := io.ReadAll(io.LimitReader(file, shot.Size+1))
	if err != nil {
		return images.Ref{}, err
	}
	if int64(len(data)) != shot.Size || fmt.Sprintf("%x", sha256.Sum256(data)) != shot.SHA256 {
		return images.Ref{}, errors.New("screenshot content does not match its receipt")
	}
	config, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width != shot.Width || config.Height != shot.Height || max(shot.Width, shot.Height) > 1568 {
		return images.Ref{}, errors.New("invalid screenshot dimensions or format")
	}
	if err := ctx.Err(); err != nil {
		return images.Ref{}, err
	}
	return put(ctx, name, data)
}
