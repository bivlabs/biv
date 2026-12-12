package plugins

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bivlabs/biv/core/internal/ext/mcpclient"
)

func ReadServers(data []byte, dir, origin string) ([]mcpclient.Config, error) {
	var cfg struct{ MCPServers, Servers map[string]json.RawMessage }
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	if (cfg.Servers == nil) == (cfg.MCPServers == nil) {
		return nil, errors.New("expected a single server definitions object")
	}
	if cfg.Servers == nil {
		cfg.Servers = cfg.MCPServers
	}
	var result []mcpclient.Config
	for _, name := range slices.Sorted(maps.Keys(cfg.Servers)) {
		c, err := ReadServer(name, cfg.Servers[name], dir, origin)
		if err != nil {
			return nil, err
		}
		result = append(result, c)
	}
	return result, nil
}

func ReadServer(name string, raw json.RawMessage, dir, origin string) (mcpclient.Config, error) {
	var s struct {
		Type, Command, URL string
		Args               []string
		Headers, Env       map[string]string
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return mcpclient.Config{}, err
	}
	if strings.TrimSpace(name) == "" || (s.Command == "") == (s.URL == "") {
		return mcpclient.Config{}, fmt.Errorf("server %q needs a name and either a command or an HTTP URL", name)
	}
	c := mcpclient.Config{Name: name, Origin: origin, Command: s.Command, Args: s.Args, URL: s.URL, Headers: s.Headers, Cwd: dir}
	if s.Command != "" {
		if s.Type != "" && s.Type != "stdio" {
			return mcpclient.Config{}, fmt.Errorf("server %q: expected stdio transport", name)
		}
		c.Transport = "stdio"
		for _, key := range slices.Sorted(maps.Keys(s.Env)) {
			if key == "" || strings.ContainsAny(key, "=\x00") || strings.ContainsRune(s.Env[key], 0) {
				return mcpclient.Config{}, fmt.Errorf("server %q: invalid environment", name)
			}
			c.Env = append(c.Env, key+"="+s.Env[key])
		}
	} else {
		u, err := url.Parse(s.URL)
		if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") ||
			(s.Type != "" && s.Type != "http" && s.Type != "streamable-http") {
			return mcpclient.Config{}, fmt.Errorf("server %q: expected a streamable HTTP endpoint", name)
		}
		c.Transport = "http"
	}
	if c.Transport == "stdio" && !filepath.IsAbs(c.Command) && strings.ContainsRune(c.Command, filepath.Separator) {
		c.Command = filepath.Join(dir, c.Command)
	}
	return c, nil
}
