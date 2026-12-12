package plugins

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/bivlabs/biv/core/internal/ext/hooks"
	"github.com/bivlabs/biv/core/internal/ext/mcpclient"
)

const schema = "https://agent-plugins.org/schemas/1.0.0/plugin.schema.json"

var (
	safeID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,127}$`)
	errJS  = errors.New("this plugin needs a JavaScript runtime; Biv reads declarative plugins only")
)

type Manifest struct {
	Name, Version, Description string
	SkillRoot                  string
	Skills                     []string
	Servers                    []mcpclient.Config
	Hooks                      []hooks.Hook
}

func (m Manifest) NeedsTrustQuestion() bool {
	return len(m.Hooks) != 0 || slices.ContainsFunc(m.Servers, func(s mcpclient.Config) bool { return s.Transport == "stdio" })
}

func Read(dir string) (Manifest, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Manifest{}, err
	}
	defer root.Close()
	if err := checkPackageEntry(root); err != nil {
		return Manifest{}, err
	}
	for _, path := range []string{"plugin.json", ".codex-plugin/plugin.json", ".claude-plugin/plugin.json"} {
		data, err := ReadDocument(root, path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return Manifest{}, err
		}
		if path == "plugin.json" {
			return readNative(root, data)
		}
		m, err := readLayout(root, path, data)
		if err != nil {
			return Manifest{}, fmt.Errorf("%s: %w", path, err)
		}
		return m, nil
	}
	for _, name := range []string{"index.js", "index.ts", "index.mjs", "index.cjs"} {
		if info, e := root.Stat(name); e == nil && info.Mode().IsRegular() {
			return Manifest{}, errJS
		}
	}
	return Manifest{}, fmt.Errorf("plugin.json: %w", fs.ErrNotExist)
}

func readNative(root *os.Root, data []byte) (Manifest, error) {
	var wire struct {
		Schema                     string `json:"$schema"`
		Name, Version, Description string
		Skills, MCPServers         string
		Main, Entry, Entrypoint    string
		Extensions                 map[string]json.RawMessage
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return Manifest{}, fmt.Errorf("plugin.json: %w", err)
	}
	if runtimeEntry(wire.Main, wire.Entry, wire.Entrypoint) {
		return Manifest{}, errJS
	}
	if wire.Schema != schema || !safeID.MatchString(wire.Name) {
		return Manifest{}, errors.New("plugin.json needs an Agent Plugins 1.0.0 $schema and a safe plugin name")
	}
	m := Manifest{Name: wire.Name, Version: wire.Version, Description: wire.Description}
	if err := m.readSkillRoot(root, wire.Skills); err != nil {
		return Manifest{}, err
	}
	mcp, err := componentPath(wire.MCPServers, "mcp.json")
	if err != nil {
		return Manifest{}, err
	}
	if data, err := ReadDocument(root, mcp); err == nil {
		m.Servers, err = ReadServers(data, root.Name(), "plugin")
		if err != nil {
			return Manifest{}, fmt.Errorf("%s: %w", mcp, err)
		}
	} else if wire.MCPServers != "" || !errors.Is(err, fs.ErrNotExist) {
		return Manifest{}, err
	}
	seen := map[string]bool{}
	for _, namespace := range []string{"fyi.biv", "com.openai"} {
		raw, ok := wire.Extensions[namespace]
		if !ok {
			continue
		}
		var ext struct{ Hooks, Main, Entry, Entrypoint string }
		if err := json.Unmarshal(raw, &ext); err != nil {
			return Manifest{}, fmt.Errorf("%s: %w", namespace, err)
		}
		if runtimeEntry(ext.Main, ext.Entry, ext.Entrypoint) || jsEntry(ext.Hooks) {
			return Manifest{}, errJS
		}
		if ext.Hooks == "" {
			continue
		}
		name, err := componentPath(ext.Hooks, "")
		if err != nil {
			return Manifest{}, err
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		data, err := ReadDocument(root, name)
		if err != nil {
			return Manifest{}, err
		}
		h, err := hooks.Parse(data, hooks.Plugin)
		if err != nil {
			return Manifest{}, fmt.Errorf("%s: %w", name, err)
		}
		m.Hooks = append(m.Hooks, h...)
	}
	return m, nil
}

func (m *Manifest) readSkillRoot(root *os.Root, path string) error {
	skillDir, err := componentPath(path, "skills")
	if err != nil {
		return err
	}
	dirs, err := fs.ReadDir(root.FS(), skillDir)
	if path == "" && errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		info, err := root.Stat(filepath.Join(skillDir, d.Name(), "SKILL.md"))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("SKILL.md must be a regular file")
		}
		m.SkillRoot = filepath.Join(root.Name(), skillDir)
		m.Skills = append(m.Skills, d.Name())
	}
	return nil
}

func componentPath(value, fallback string) (string, error) {
	if value == "" {
		return fallback, nil
	}
	name := strings.TrimSuffix(strings.TrimPrefix(value, "./"), "/")
	if name == "." || !fs.ValidPath(name) || strings.ContainsAny(name, "\\:\x00") {
		return "", fmt.Errorf("component path %q must stay inside the plugin", value)
	}
	return name, nil
}

func ReadDocument(root *os.Root, path string) ([]byte, error) {
	info, err := root.Stat(path)
	if err != nil {
		return nil, err
	}
	const limit = 1 << 20
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, fmt.Errorf("%s must be a regular file under 1 MiB", path)
	}
	f, err := root.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if len(data) > limit {
		return nil, fmt.Errorf("%s exceeds 1 MiB", path)
	}
	return data, err
}

func jsEntry(paths ...string) bool {
	for _, p := range paths {
		switch strings.ToLower(filepath.Ext(p)) {
		case ".js", ".ts", ".mjs", ".cjs", ".mts", ".cts":
			return true
		}
	}
	return false
}

func runtimeEntry(values ...string) bool {
	if jsEntry(values...) {
		return true
	}
	for _, value := range values {
		words := strings.Fields(value)
		if len(words) != 0 {
			switch filepath.Base(words[0]) {
			case "node", "npm", "npx", "pnpm", "yarn", "bun", "deno":
				return true
			}
		}
	}
	return false
}

func checkPackageEntry(root *os.Root) error {
	data, err := ReadDocument(root, "package.json")
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var pkg struct {
		Main    string
		Scripts map[string]string
	}
	if err := json.Unmarshal(data, &pkg); err != nil {
		return fmt.Errorf("package.json: %w", err)
	}
	if pkg.Main != "" || pkg.Scripts["start"] != "" || pkg.Scripts["plugin"] != "" {
		return errJS
	}
	return nil
}
