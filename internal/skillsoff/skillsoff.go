package skillsoff

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/bivhome"
)

const MaxSent = 64

type skillsFile struct {
	Version    int                 `json:"version"`
	Off        []string            `json:"off"`
	Workspaces map[string][]string `json:"workspaces,omitempty"`
}

func Path() (string, error) {
	dir, err := bivhome.Settings()
	if err != nil {
		return "", fmt.Errorf("locate the skills file: %w", err)
	}
	return filepath.Join(dir, "skills.json"), nil
}

func Switches(workspace string) (func() ([]string, error), func([]string) error) {
	path, err := Path()
	if err != nil {
		return func() ([]string, error) { return nil, err }, func([]string) error { return err }
	}
	read := func() ([]string, error) {
		f, err := loadSkillsFile(path)
		return append(slices.Clone(f.Off), f.Workspaces[workspace]...), err
	}
	return read, func(off []string) error { return saveSkillsOff(path, workspace, off) }
}

func loadSkillsFile(path string) (skillsFile, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return skillsFile{Version: 1}, nil
	}
	if err != nil {
		return skillsFile{}, err
	}
	var f skillsFile
	if json.Unmarshal(data, &f) != nil || f.Version != 1 {
		return skillsFile{}, fmt.Errorf("%s is not a Biv skills file", path)
	}
	return f, nil
}

func saveSkillsOff(path, workspace string, off []string) error {
	f, err := loadSkillsFile(path)
	if err != nil {
		return err
	}
	var own []string
	f.Off = nil
	for _, key := range off {
		if strings.HasPrefix(key, "pack/") {
			f.Off = append(f.Off, key)
		} else {
			own = append(own, key)
		}
	}
	slices.Sort(f.Off)
	slices.Sort(own)
	f.Off, own = slices.Compact(f.Off), slices.Compact(own)
	delete(f.Workspaces, workspace)
	if len(own) > 0 {
		if f.Workspaces == nil {
			f.Workspaces = map[string][]string{}
		}
		f.Workspaces[workspace] = own
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".skills-*.json")
	if err != nil {
		return err
	}
	_, err = tmp.Write(append(data, '\n'))
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

func Pack() ([]string, error) {
	path, err := Path()
	if err != nil {
		return nil, err
	}
	f, err := loadSkillsFile(path)
	if err != nil {
		return nil, err
	}
	var off []string
	for _, key := range f.Off {
		if id, ok := strings.CutPrefix(key, "pack/"); ok && id != "" {
			off = append(off, key)
		}
	}
	slices.Sort(off)
	off = slices.Compact(off)
	return off[:min(len(off), MaxSent)], nil
}

func Options() (*p.TurnOptions, error) {
	off, err := Pack()
	if err != nil || len(off) == 0 {
		return nil, err
	}
	return &p.TurnOptions{SkillsOff: off}, nil
}
