package runtimes

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const (
	maxFolderEntries = 8192
	maxFolderBytes   = 512 << 20
)

func extractFolder(ctx context.Context, pin folderRelease, archive, dir string, maxEntries int, maxBytes int64) error {
	if !strings.HasSuffix(pin.url, ".tar.gz") {
		return errors.New("unknown runtime archive format")
	}
	root, _, _ := strings.Cut(pin.member, "/")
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
	var links []string
	entries, written := 0, int64(0)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entries++; entries > maxEntries {
			return fmt.Errorf("runtime archive has more than %d entries", maxEntries)
		}
		name := strings.TrimSuffix(h.Name, "/")
		if !fs.ValidPath(name) || strings.ContainsAny(name, "\\:\x00") || name != root && !strings.HasPrefix(name, root+"/") {
			return fmt.Errorf("unsafe runtime archive entry: %q", h.Name)
		}
		target := filepath.Join(dir, filepath.FromSlash(name))
		if err := folderParentsReal(dir, name); err != nil {
			return err
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.Mkdir(target, 0700); err != nil && !folderIsReal(target) {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if written += h.Size; h.Size < 0 || written > maxBytes {
				return fmt.Errorf("runtime archive unpacks to more than %d bytes", maxBytes)
			}
			if err := folderFile(target, h, tr); err != nil {
				return err
			}
		case tar.TypeSymlink:
			resolved := path.Join(path.Dir(name), h.Linkname)
			if path.IsAbs(h.Linkname) || resolved != root && !strings.HasPrefix(resolved, root+"/") {
				return fmt.Errorf("runtime archive link leaves its folder: %q", h.Name)
			}
			if err := os.Symlink(h.Linkname, target); err != nil {
				return err
			}
			links = append(links, target)
		default:
			return fmt.Errorf("unsupported runtime archive entry type for %q", h.Name)
		}
	}
	if len(links) == 0 {
		return nil
	}
	top, err := filepath.EvalSymlinks(filepath.Join(dir, root))
	if err != nil {
		return err
	}
	for _, link := range links {
		real, err := filepath.EvalSymlinks(link)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if real != top && !strings.HasPrefix(real, top+string(filepath.Separator)) {
			return fmt.Errorf("runtime archive link leaves its folder: %q", link)
		}
	}
	return nil
}

func folderParentsReal(dir, name string) error {
	at := dir
	parts := strings.Split(name, "/")
	for _, part := range parts[:len(parts)-1] {
		at = filepath.Join(at, part)
		info, err := os.Lstat(at)
		if errors.Is(err, fs.ErrNotExist) {
			if err := os.Mkdir(at, 0700); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("runtime archive entry is reached through a link: %q", name)
		}
	}
	return nil
}

func folderIsReal(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir()
}

func folderFile(target string, h *tar.Header, r io.Reader) error {
	mode := os.FileMode(0600)
	if h.FileInfo().Mode().Perm()&0100 != 0 {
		mode = 0700
	}
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	n, copyErr := io.Copy(out, io.LimitReader(r, h.Size))
	if err := errors.Join(copyErr, out.Close()); err != nil {
		return err
	}
	if n != h.Size {
		return fmt.Errorf("runtime archive entry is short: %q", h.Name)
	}
	return nil
}
