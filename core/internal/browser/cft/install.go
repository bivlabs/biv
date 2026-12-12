package cft

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/bivlabs/biv/core/internal/ext/runtimes"
)

const product = "Google Chrome for Testing"

func Installed(ctx context.Context, root string) (string, *runtimes.Download, error) {
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	p, ok := pins[runtime.GOARCH]
	if !ok || runtime.GOOS != "darwin" {
		return "", nil, os.ErrNotExist
	}
	dest, _, path := p.paths(root)
	for _, dir := range []string{root, filepath.Dir(dest), dest} {
		st, err := os.Lstat(dir)
		if err != nil || !st.IsDir() {
			return "", nil, fmt.Errorf("missing browser installation: %s", dir)
		}
	}
	return p.installed(dest, path)
}

func (p release) paths(root string) (dest, member, path string) {
	dest = filepath.Join(root, "cft", version+"-"+p.platform)
	member = filepath.Join("chrome-"+p.platform, product+".app")
	return dest, member, filepath.Join(dest, member, "Contents", "MacOS", product)
}

func Ensure(ctx context.Context, browserRoot string) (string, *runtimes.Download, error) {
	return ensureBrowser(ctx, browserRoot, false)
}

func Repair(ctx context.Context, browserRoot string) (string, *runtimes.Download, error) {
	return ensureBrowser(ctx, browserRoot, true)
}

func ensureBrowser(ctx context.Context, browserRoot string, repair bool) (string, *runtimes.Download, error) {
	p, ok := pins[runtime.GOARCH]
	if runtime.GOOS != "darwin" || !ok {
		return "", nil, fmt.Errorf("no pinned browser for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	return p.install(ctx, browserRoot, &http.Client{Timeout: 10 * time.Minute}, func(ctx context.Context, app string) error {
		return exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--deep", "--strict", app).Run()
	}, repair)
}

func (p release) ensure(ctx context.Context, browserRoot string, client *http.Client, verify func(context.Context, string) error) (string, *runtimes.Download, error) {
	return p.install(ctx, browserRoot, client, verify, false)
}

func (p release) install(ctx context.Context, browserRoot string, client *http.Client, verify func(context.Context, string) error, repair bool) (string, *runtimes.Download, error) {
	if !filepath.IsAbs(browserRoot) {
		return "", nil, errors.New("browser data directory must be absolute")
	}
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	parent := filepath.Join(browserRoot, "cft")
	if err := os.MkdirAll(filepath.Dir(browserRoot), 0700); err != nil {
		return "", nil, err
	}
	for _, dir := range []string{browserRoot, parent} {
		if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", nil, err
		}
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
			return "", nil, fmt.Errorf("invalid browser directory: %s", dir)
		}
	}
	dest, member, path := p.paths(browserRoot)
	executable := filepath.Join(member, "Contents", "MacOS", product)
	var damaged os.FileInfo
	if info, err := os.Lstat(dest); err == nil {
		if !info.IsDir() && !repair {
			return "", nil, fmt.Errorf("invalid browser installation: %s", dest)
		}
		if info.IsDir() {
			got, notice, err := p.installed(dest, path)
			if !repair || err == nil && verify(ctx, filepath.Join(dest, member)) == nil {
				return got, notice, err
			}
		}
		damaged = info
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", nil, err
	}
	stage, err := os.MkdirTemp(parent, ".install-")
	if err != nil {
		return "", nil, err
	}
	defer os.RemoveAll(stage)
	archive := filepath.Join(stage, "download.zip")
	if err := runtimes.DownloadVerified(ctx, client, p.url(), p.digest, p.size, archive); err != nil {
		return "", nil, err
	}
	st, err := os.Stat(archive)
	if err != nil {
		return "", nil, err
	}
	if st.Size() != p.size {
		return "", nil, fmt.Errorf("browser archive size: got %d, want %d", st.Size(), p.size)
	}
	unpacked := filepath.Join(stage, "unpacked")
	if err := exec.CommandContext(ctx, "/usr/bin/ditto", "-x", "-k", archive, unpacked).Run(); err != nil {
		return "", nil, fmt.Errorf("extract browser: %w", err)
	}
	if err := checkExecutable(filepath.Join(unpacked, executable)); err != nil {
		return "", nil, err
	}
	if err := verify(ctx, filepath.Join(unpacked, member)); err != nil {
		return "", nil, fmt.Errorf("verify browser signature: %w", err)
	}
	if err := os.WriteFile(filepath.Join(unpacked, ".complete"), []byte(p.digest), 0600); err != nil {
		return "", nil, err
	}
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	if damaged != nil {
		if err := runtimes.ReplaceDamaged(unpacked, dest, damaged); err != nil {
			return "", nil, err
		}
	} else if err := os.Rename(unpacked, dest); err != nil {
		if st, e := os.Lstat(dest); e == nil && st.IsDir() {
			return p.installed(dest, path)
		}
		return "", nil, err
	}
	return path, &runtimes.Download{Name: product, Version: version}, nil
}

func (p release) installed(dest, path string) (string, *runtimes.Download, error) {
	marker := filepath.Join(dest, ".complete")
	info, err := os.Lstat(marker)
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(p.digest)) {
		return "", nil, fmt.Errorf("invalid browser installation marker: %s", marker)
	}
	data, err := os.ReadFile(marker)
	if err != nil || string(data) != p.digest {
		return "", nil, fmt.Errorf("browser installation does not match the pin: %s", dest)
	}
	if err := checkExecutable(path); err != nil {
		return "", nil, err
	}
	return path, nil, nil
}

func checkExecutable(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 || info.Size() == 0 {
		return fmt.Errorf("invalid browser executable: %s", path)
	}
	return nil
}
