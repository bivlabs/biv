package plugins

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/bivlabs/biv/core/internal/ext/trust"
)

type Installed struct {
	Manifest
	Dir    string
	Digest trust.Fingerprint
}

const payload = "package"
const marker = ".complete"

func Install(ctx context.Context, dataDir, source string) (Installed, error) {
	if source == "" {
		return Installed{}, errors.New("select a plugin folder or git URL")
	}
	base, err := pluginBase(dataDir, true)
	if err != nil {
		return Installed{}, err
	}
	stage, err := os.MkdirTemp(base, ".install-")
	if err != nil {
		return Installed{}, err
	}
	defer os.RemoveAll(stage)
	tree := filepath.Join(stage, payload)
	if strings.Contains(source, "://") {
		err = clone(ctx, stage, source)
	} else {
		err = copyTree(ctx, source, tree)
	}
	if err != nil {
		return Installed{}, err
	}
	digest, err := trust.PluginFingerprint(tree)
	if err != nil {
		return Installed{}, err
	}
	m, err := Read(tree)
	if err != nil {
		return Installed{}, err
	}
	target := filepath.Join(base, m.Name, string(digest))
	if err := realDir(filepath.Dir(target), true); err != nil {
		return Installed{}, err
	}
	if err := ctx.Err(); err != nil {
		return Installed{}, err
	}
	if _, err := os.Lstat(target); errors.Is(err, fs.ErrNotExist) {
		if err := os.WriteFile(filepath.Join(stage, marker), []byte(digest), 0600); err != nil {
			return Installed{}, err
		}
		if err := os.Rename(stage, target); err != nil {
			if _, statErr := os.Lstat(target); statErr != nil {
				return Installed{}, err
			}
		}
	} else if err != nil {
		return Installed{}, err
	}
	return Load(dataDir, m.Name, digest)
}

func Load(dataDir, id string, digest trust.Fingerprint) (Installed, error) {
	dir, err := versionDir(dataDir, id, digest)
	if err != nil {
		return Installed{}, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Installed{}, err
	}
	defer root.Close()
	b, err := ReadDocument(root, marker)
	if err != nil || string(b) != string(digest) {
		return Installed{}, errors.New("plugin installation is incomplete")
	}
	tree := filepath.Join(dir, payload)
	if err := realDir(tree, false); err != nil {
		return Installed{}, err
	}
	actual, err := trust.PluginFingerprint(tree)
	if err != nil {
		return Installed{}, err
	}
	if actual != digest {
		return Installed{}, errors.New("installed plugin files changed; install and review the new version")
	}
	m, err := Read(tree)
	if err != nil {
		return Installed{}, err
	}
	if m.Name != id {
		return Installed{}, errors.New("installed plugin name does not match its directory")
	}
	return Installed{m, tree, digest}, nil
}

func Uninstall(dataDir, id string, digest trust.Fingerprint) error {
	dir, err := versionDir(dataDir, id, digest)
	if err != nil {
		return err
	}
	parent, err := os.OpenRoot(filepath.Dir(dir))
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.RemoveAll(string(digest))
}

func versionDir(dataDir, id string, digest trust.Fingerprint) (string, error) {
	if !safeID.MatchString(id) || len(digest) != 64 || strings.Trim(string(digest), "0123456789abcdef") != "" {
		return "", errors.New("invalid plugin name or digest")
	}
	base, err := pluginBase(dataDir, false)
	if err != nil {
		return "", err
	}
	parent := filepath.Join(base, id)
	if err := realDir(parent, false); err != nil {
		return "", err
	}
	dir := filepath.Join(parent, string(digest))
	return dir, realDir(dir, false)
}

func pluginBase(dataDir string, create bool) (string, error) {
	if !filepath.IsAbs(dataDir) {
		return "", errors.New("plugin data directory must be absolute")
	}
	data, err := filepath.EvalSymlinks(dataDir)
	if err != nil {
		return "", err
	}
	base := filepath.Join(data, "plugins")
	return base, realDir(base, create)
}

func realDir(path string, create bool) error {
	if create {
		if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
	}
	info, err := os.Lstat(path)
	if err == nil && !info.IsDir() {
		return fmt.Errorf("%s must be a directory, not a file or link", path)
	}
	return err
}

func copyTree(ctx context.Context, source, dest string) error {
	abs, err := filepath.Abs(source)
	if err != nil {
		return err
	}
	src, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return err
	}
	if jsEntry(src) {
		if info, err := os.Stat(src); err == nil && info.Mode().IsRegular() {
			return errJS
		}
	}
	if rel, err := filepath.Rel(src, dest); err != nil || filepath.IsLocal(rel) {
		return errors.New("plugin source cannot contain the installation directory")
	}
	root, err := os.OpenRoot(src)
	if err != nil {
		return err
	}
	defer root.Close()
	return fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if strings.EqualFold(entry.Name(), ".git") {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		dst := filepath.Join(dest, name)
		info, err := entry.Info()
		if err != nil {
			return err
		}
		switch {
		case entry.IsDir():
			return os.Mkdir(dst, info.Mode().Perm()|0700)
		case entry.Type()&os.ModeSymlink != 0:
			target, err := root.Readlink(name)
			if err != nil {
				return err
			}
			return os.Symlink(target, dst)
		case entry.Type().IsRegular():
			f, err := root.Open(name)
			if err != nil {
				return err
			}
			defer f.Close()
			out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
			if err != nil {
				return err
			}
			_, err = io.Copy(out, f)
			return errors.Join(err, out.Close())
		default:
			return fmt.Errorf("unsupported plugin file %q", name)
		}
	})
}
