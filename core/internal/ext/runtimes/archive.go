package runtimes

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
)

func extract(ctx context.Context, pin release, archive, executable string) error {
	found := false
	visit := func(name string, mode fs.FileMode, r io.Reader) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if mode.IsDir() {
			name = strings.TrimSuffix(name, "/")
		}
		if !fs.ValidPath(name) || strings.ContainsAny(name, "\\:\x00") || (mode.Type() != fs.ModeDir && !mode.IsRegular()) {
			return fmt.Errorf("unsafe runtime archive entry: %q", name)
		}
		if name != pin.member {
			return nil
		}
		if found || !mode.IsRegular() {
			return fmt.Errorf("invalid runtime member: %q", name)
		}
		found = true
		out, err := os.OpenFile(executable, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		const maxBinary = 256 << 20
		n, copyErr := io.Copy(out, io.LimitReader(r, maxBinary+1))
		if err := errors.Join(copyErr, out.Close()); err != nil {
			return err
		}
		if n == 0 || n > maxBinary {
			return fmt.Errorf("invalid runtime executable size: %d", n)
		}
		return nil
	}
	var err error
	switch {
	case strings.HasSuffix(pin.url, ".zip"):
		err = visitZip(archive, pin.member, visit)
	case strings.HasSuffix(pin.url, ".tar.gz"):
		err = visitTar(archive, visit)
	default:
		return errors.New("unknown runtime archive format")
	}
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("runtime archive has no %q", pin.member)
	}
	return nil
}

type visitor func(name string, mode fs.FileMode, r io.Reader) error

func visitZip(archive, member string, visit visitor) error {
	z, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer z.Close()
	for _, e := range z.File {
		if e.Name != member {
			if err := visit(e.Name, e.Mode(), nil); err != nil {
				return err
			}
			continue
		}
		r, err := e.Open()
		if err != nil {
			return err
		}
		if err := errors.Join(visit(e.Name, e.Mode(), r), r.Close()); err != nil {
			return err
		}
	}
	return nil
}

func visitTar(archive string, visit visitor) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		switch h.Typeflag {
		case tar.TypeReg, tar.TypeRegA, tar.TypeDir:
		default:
			return fmt.Errorf("unsupported runtime archive entry type for %q", h.Name)
		}
		if err := visit(h.Name, h.FileInfo().Mode(), tr); err != nil {
			return err
		}
	}
}
