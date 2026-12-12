package extbind

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bivlabs/biv/core/internal/ext/hooks"
	"github.com/bivlabs/biv/core/internal/ext/mcpclient"
	"github.com/bivlabs/biv/core/internal/ext/plugins"
	"github.com/bivlabs/biv/core/internal/ext/trust"
)

type projectDefinition struct {
	Root    string
	Digest  trust.Fingerprint
	Hooks   []hooks.Hook
	Servers []mcpclient.Config
}

func readProject(workspace string) (p projectDefinition, err error) {
	p.Root, err = filepath.EvalSymlinks(workspace)
	if err != nil {
		return p, err
	}
	root, err := os.OpenRoot(p.Root)
	if err != nil {
		return p, err
	}
	defer root.Close()
	defs := map[string]json.RawMessage{}
	var words []string
	for _, name := range []string{".mcp.json", ".biv/hooks.json"} {
		data, err := plugins.ReadDocument(root, name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return p, err
		}
		defs[name] = data
		if name == ".mcp.json" {
			p.Servers, err = plugins.ReadServers(data, p.Root, "project")
			if err != nil {
				return p, err
			}
			for _, s := range p.Servers {
				if s.Command != "" {
					words = append(words, s.Command)
					words = append(words, s.Args...)
					if slices.Contains([]string{"sh", "bash", "zsh", "dash"}, filepath.Base(s.Command)) {
						for i := 0; i+1 < len(s.Args); i++ {
							if s.Args[i] == "-c" {
								refs, err := projectWords(s.Args[i+1])
								if err != nil {
									return p, err
								}
								words = append(words, refs...)
								break
							}
						}
					}
				}
			}
			continue
		}
		p.Hooks, err = hooks.Parse(data, hooks.Project)
		if err != nil {
			return p, err
		}
		for _, h := range p.Hooks {
			args, err := projectWords(h.Command)
			if err != nil {
				return p, fmt.Errorf("cannot identify files in project hook; use a script path: %w", err)
			}
			words = append(words, args...)
		}
	}
	if len(p.Servers)+len(p.Hooks) == 0 {
		return p, nil
	}
	var refs []string
	for _, word := range words {
		if _, v, ok := strings.Cut(word, "="); ok {
			words = append(words, v)
		}
	}
	for _, word := range words {
		if word == "" {
			continue
		}
		if slices.Contains(strings.Split(word, "/"), "..") {
			return p, fmt.Errorf("project file reference contains parent traversal: %q", word)
		}
		if filepath.IsAbs(word) {
			word, err = filepath.Rel(p.Root, word)
			if err != nil {
				return p, err
			}
			if !filepath.IsLocal(word) {
				continue
			}
		}
		info, err := root.Stat(word)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return p, err
		}
		if !info.IsDir() {
			refs = append(refs, word)
		}
	}
	raw, err := json.Marshal(defs)
	if err != nil {
		return p, err
	}
	p.Digest, err = trust.ProjectFingerprint(p.Root, raw, refs)
	return p, err
}

func projectWords(command string) ([]string, error) {
	words, err := hooks.ReferenceWords(command)
	if err != nil {
		return nil, err
	}
	for i, w := range words {
		switch w {
		case "cd", "eval", "pushd", "popd":
			return nil, fmt.Errorf("use a project script file instead of %q in a project hook", w)
		case "-c":
			if i+1 < len(words) {
				more, err := projectWords(words[i+1])
				if err != nil {
					return nil, err
				}
				words = append(words, more...)
			}
		}
	}
	return words, nil
}
