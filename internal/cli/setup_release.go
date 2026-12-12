package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/bivlabs/biv/internal/release"
)

type setupRelease struct {
	Source    string `json:"source"`
	Installer string `json:"installer"`
	Directory string `json:"install_directory"`
	Pin       string `json:"inventory_sha256"`
	Biv       string `json:"biv_sha256"`
	Core      string `json:"core_sha256"`
	Computer  string `json:"computer_sha256"`
	Video     string `json:"video_sha256"`
}

func localSetupRelease(config string) (setupRelease, error) {
	path := filepath.Join(config, "setup-release.json")
	var r setupRelease
	if source := os.Getenv("BIV_SETUP_SOURCE"); source != "" {
		var err error
		r.Source, err = filepath.Abs(source)
		if err != nil {
			return r, err
		}
		r.Installer, err = filepath.Abs(os.Getenv("BIV_SETUP_INSTALLER"))
		if err != nil {
			return r, err
		}
		r.Pin, r.Directory = os.Getenv("BIV_INSTALL_PIN"), os.Getenv("BIV_SETUP_BIN")
		data, err := os.ReadFile(filepath.Join(r.Source, "inventory.json"))
		sum := sha256.Sum256(data)
		if err != nil || hex.EncodeToString(sum[:]) != r.Pin {
			return r, errors.New("release inventory changed after installation")
		}
		var inv release.Inventory
		if err := json.Unmarshal(data, &inv); err != nil {
			return r, err
		}
		if err := release.Complete(inv); err != nil {
			return r, err
		}
		for _, e := range inv.Entries {
			if e.Target == runtime.GOARCH {
				switch e.Program {
				case "biv":
					r.Biv = e.MemberSHA256
				case "biv-core":
					r.Core = e.MemberSHA256
				case "biv-computer":
					r.Computer = e.MemberSHA256
				case "biv-video":
					r.Video = e.MemberSHA256
				}
			}
		}
		if r.Biv == "" || r.Core == "" || r.Computer == "" || r.Video == "" || !filepath.IsAbs(r.Directory) {
			return r, errors.New("incomplete release identity")
		}
		data, err = json.Marshal(r)
		if err != nil {
			return r, err
		}
		if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
			return r, nil
		}
		f, err := os.CreateTemp(config, ".setup-release-")
		if err != nil {
			return r, err
		}
		defer os.Remove(f.Name())
		_, err = f.Write(data)
		if err := errors.Join(err, f.Close()); err != nil {
			return r, err
		}
		return r, os.Rename(f.Name(), path)
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return r, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &r)
	}
	return r, err
}

func quoteSetup(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }

func (r setupRelease) installStep() string {
	if r.Source == "" {
		return "rerun_original_installer"
	}
	return "BIV_SETUP_AFTER_REPAIR=1 BIV_INVENTORY_SHA256=" + quoteSetup(r.Pin) + " BIV_INSTALL_DIR=" + quoteSetup(r.Directory) +
		" /bin/sh " + quoteSetup(r.Installer) + " --source " + quoteSetup(r.Source)
}
