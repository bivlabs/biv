package plugins

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/bivlabs/biv/core/internal/ext/hooks"
)

func readLayout(root *os.Root, path string, data []byte) (Manifest, error) {
	var w struct {
		Name, Version, Description string
		Main, Entry, Entrypoint    string
		Skills, MCPServers, Hooks  json.RawMessage
	}
	if err := json.Unmarshal(data, &w); err != nil {
		return Manifest{}, err
	}
	if runtimeEntry(w.Main, w.Entry, w.Entrypoint) {
		return Manifest{}, errJS
	}
	if !safeID.MatchString(w.Name) {
		return Manifest{}, errors.New("expected a safe plugin name")
	}
	m := Manifest{Name: w.Name, Version: w.Version, Description: w.Description}
	additive := path == ".claude-plugin/plugin.json"
	if err := layoutSkills(root, &m, w.Skills, additive); err != nil {
		return Manifest{}, fmt.Errorf("skills: %w", err)
	}
	names := map[string]bool{}
	err := layoutDocuments(root, w.MCPServers, ".mcp.json", additive, func(data []byte, inline bool) error {
		if inline {
			data = wrapObject("mcpServers", data)
		}
		servers, err := ReadServers(data, root.Name(), "plugin")
		if err != nil {
			return err
		}
		for _, s := range servers {
			if names[s.Name] {
				return fmt.Errorf("duplicate server %q", s.Name)
			}
			names[s.Name] = true
			m.Servers = append(m.Servers, s)
		}
		return nil
	})
	if err != nil {
		return Manifest{}, fmt.Errorf("mcpServers: %w", err)
	}
	err = layoutDocuments(root, w.Hooks, "hooks/hooks.json", additive, func(data []byte, inline bool) error {
		if inline {
			var cfg struct{ Hooks json.RawMessage }
			if err := json.Unmarshal(data, &cfg); err != nil {
				return err
			}
			if cfg.Hooks == nil {
				data = wrapObject("hooks", data)
			}
		}
		h, err := hooks.Parse(data, hooks.Plugin)
		if err == nil {
			m.Hooks = append(m.Hooks, h...)
		}
		return err
	})
	if err != nil {
		return Manifest{}, fmt.Errorf("hooks: %w", err)
	}
	return m, nil
}

func wrapObject(key string, value json.RawMessage) []byte {
	return append(append([]byte(`{"`+key+`":`), value...), '}')
}

func layoutEntries(raw json.RawMessage) ([]json.RawMessage, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if raw[0] != '[' {
		return []json.RawMessage{raw}, nil
	}
	var entries []json.RawMessage
	err := json.Unmarshal(raw, &entries)
	return entries, err
}

func layoutPath(raw json.RawMessage) (string, error) {
	var path string
	if err := json.Unmarshal(raw, &path); err != nil || path == "" {
		return "", errors.New("expected a nonempty component path")
	}
	return componentPath(path, "")
}

func layoutSkills(root *os.Root, m *Manifest, raw json.RawMessage, additive bool) error {
	if raw == nil || additive {
		if err := m.readSkillRoot(root, ""); err != nil {
			return err
		}
	}
	entries, err := layoutEntries(raw)
	if err != nil {
		return err
	}
	for _, item := range entries {
		path, err := layoutPath(item)
		if err != nil {
			return err
		}
		if m.SkillRoot == filepath.Join(root.Name(), path) {
			continue
		}
		if _, err := root.Stat(filepath.Join(path, "SKILL.md")); err == nil {
			return errors.New("expected a directory containing skill folders, not an individual skill")
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		before := m.SkillRoot
		if err := m.readSkillRoot(root, path); err != nil {
			return err
		}
		if before != "" && before != m.SkillRoot {
			return errors.New("only one plugin skill root is supported")
		}
	}
	return nil
}

func layoutDocuments(root *os.Root, raw json.RawMessage, fallback string, additive bool, consume func([]byte, bool) error) error {
	seen := map[string]bool{}
	read := func(path string) error {
		if seen[path] {
			return nil
		}
		if jsEntry(path) {
			return errJS
		}
		data, err := ReadDocument(root, path)
		if err != nil {
			return err
		}
		seen[path] = true
		if err := consume(data, false); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		return nil
	}
	if raw == nil || additive {
		if err := read(fallback); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	entries, err := layoutEntries(raw)
	if err != nil {
		return err
	}
	for _, item := range entries {
		if item[0] == '{' {
			if err := consume(item, true); err != nil {
				return err
			}
		} else {
			path, err := layoutPath(item)
			if err != nil {
				return err
			}
			if err := read(path); err != nil {
				return err
			}
		}
	}
	return nil
}
