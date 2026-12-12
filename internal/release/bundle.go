package release

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const pinMarker = "@BIV_INVENTORY_SHA256@"

type Options struct {
	From, Dir, Installer, Script, Team string
	Notarized                          bool
}

func Assemble(ctx context.Context, o Options, inspector Inspector) (Inventory, error) {
	dir, err := filepath.Abs(o.Dir)
	if err != nil {
		return Inventory{}, err
	}
	installer, err := filepath.Abs(o.Installer)
	if err != nil {
		return Inventory{}, err
	}
	if rel, err := filepath.Rel(dir, installer); err != nil || rel == "." || !strings.HasPrefix(rel, "..") {
		return Inventory{}, errors.New("keep the pinned installer outside the release folder")
	}
	template, err := os.ReadFile(o.Script)
	if err != nil {
		return Inventory{}, err
	}
	if strings.Count(string(template), pinMarker) != 1 {
		return Inventory{}, errors.New("installer template has no single pin marker")
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		return Inventory{}, err
	}
	var sums strings.Builder
	for _, p := range programs {
		for _, arch := range arches {
			asset := assetName(p.name, arch)
			if err := packProgram(filepath.Join(o.From, arch, p.name), filepath.Join(dir, asset), p.name); err != nil {
				return Inventory{}, fmt.Errorf("%s: %w", asset, err)
			}
			digest, _, err := hashFile(filepath.Join(dir, asset))
			if err != nil {
				return Inventory{}, err
			}
			fmt.Fprintf(&sums, "%s  %s\n", digest, asset)
		}
	}
	if err := create(filepath.Join(dir, "SHA256SUMS"), []byte(sums.String()), 0o644); err != nil {
		return Inventory{}, err
	}
	inv, err := Inspect(ctx, dir, o.Team, inspector)
	if err != nil {
		return inv, err
	}
	if o.Notarized {
		inv.Notarization = Accepted
	}
	if err := Complete(inv); err != nil {
		return inv, err
	}
	var manifest bytes.Buffer
	enc := json.NewEncoder(&manifest)
	enc.SetIndent("", "  ")
	if err := enc.Encode(inv); err != nil {
		return inv, err
	}
	if err := create(filepath.Join(dir, "inventory.json"), manifest.Bytes(), 0o644); err != nil {
		return inv, err
	}
	pin := sha256.Sum256(manifest.Bytes())
	pinned := strings.Replace(string(template), pinMarker, hex.EncodeToString(pin[:]), 1)
	return inv, create(installer, []byte(pinned), 0o755)
}

func packProgram(source, archive, name string) (err error) {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("not a regular file")
	}
	out, err := os.OpenFile(archive, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, out.Close()) }()
	gz := gzip.NewWriter(out)
	tw := tar.NewWriter(gz)
	header := &tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o755, Size: info.Size(), ModTime: time.Unix(0, 0), Format: tar.FormatUSTAR}
	if err := tw.WriteHeader(header); err != nil {
		return err
	}
	if n, err := io.Copy(tw, in); err != nil || n != info.Size() {
		return errors.Join(err, errors.New("program changed while packing"))
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

func create(path string, data []byte, mode os.FileMode) (err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	if _, err := f.Write(data); err != nil {
		return err
	}
	return f.Chmod(mode)
}
