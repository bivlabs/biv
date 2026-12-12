package lsp

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Language struct {
	Name           string            `json:"name"`
	Server         string            `json:"server"`
	Args           []string          `json:"args,omitempty"`
	LanguageIDs    map[string]string `json:"language_ids"`
	Initialization json.RawMessage   `json:"initialization,omitempty"`
	ServerStatus   bool              `json:"server_status,omitempty"`
}

var DefaultLanguages = []Language{
	{Name: "Go", Server: "gopls", Args: []string{"serve"}, LanguageIDs: map[string]string{".go": "go"}},
	{Name: "Python", Server: "basedpyright-langserver", Args: []string{"--stdio"},
		LanguageIDs: map[string]string{".py": "python", ".pyi": "python"}},
	{Name: "TypeScript and JavaScript", Server: "typescript-language-server", Args: []string{"--stdio"},
		LanguageIDs: map[string]string{".ts": "typescript", ".mts": "typescript", ".cts": "typescript",
			".tsx": "typescriptreact", ".js": "javascript", ".mjs": "javascript", ".cjs": "javascript",
			".jsx": "javascriptreact"}},
	{Name: "Rust", Server: "rust-analyzer", LanguageIDs: map[string]string{".rs": "rust"}, ServerStatus: true,
		Initialization: json.RawMessage(`{"cargo":{"buildScripts":{"enable":false}},"procMacro":{"enable":false}}`)},
	{Name: "C and C++", Server: "clangd", LanguageIDs: map[string]string{".c": "c", ".h": "cpp", ".cc": "cpp",
		".cpp": "cpp", ".cxx": "cpp", ".hh": "cpp", ".hpp": "cpp", ".hxx": "cpp"}},
	{Name: "Swift", Server: "sourcekit-lsp", LanguageIDs: map[string]string{".swift": "swift"}},
}

type LanguageStatus struct {
	Name       string   `json:"name"`
	Server     string   `json:"server"`
	Extensions []string `json:"extensions"`
	Installed  bool     `json:"installed"`
}

type CodeMapConfig struct {
	Languages    []Language
	Find         func(name string) (string, error)
	Now          func() time.Time
	Idle         time.Duration
	PerWorkspace int
}

type CodeMap struct {
	manager *Manager
	config  CodeMapConfig
	mu      sync.Mutex
	servers map[mapKey]*mappedServer
	starts  uint64
}

type mapKey struct{ workspace, server string }

type mappedServer struct {
	id       string
	lastUsed time.Time
}

func NewCodeMap(manager *Manager, config CodeMapConfig) *CodeMap {
	return &CodeMap{manager: manager, config: config, servers: make(map[mapKey]*mappedServer)}
}

func FindServer(name string) (string, error) {
	if path, err := exec.LookPath(name); err == nil {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	for _, dir := range []string{filepath.Join(home, ".local", "bin"), filepath.Join(home, "go", "bin"),
		filepath.Join(home, ".cargo", "bin"), "/opt/homebrew/bin", "/usr/local/bin"} {
		if path := filepath.Join(dir, name); executableFile(path) {
			return path, nil
		}
	}
	return "", fmt.Errorf("%w: %s", exec.ErrNotFound, name)
}

func (c *CodeMap) Languages() []LanguageStatus {
	statuses := make([]LanguageStatus, 0, len(c.config.Languages))
	for _, language := range c.config.Languages {
		_, err := c.config.Find(language.Server)
		statuses = append(statuses, LanguageStatus{Name: language.Name, Server: language.Server,
			Extensions: slices.Sorted(maps.Keys(language.LanguageIDs)), Installed: err == nil})
	}
	return statuses
}

func (c *CodeMap) Query(ctx context.Context, workspace string, request QueryRequest) (Result, error) {
	if err := request.Validate(); err != nil {
		return Result{}, err
	}
	language, err := c.language(request.Path)
	if err != nil {
		return Result{}, err
	}
	id, err := c.ensure(ctx, workspace, language)
	if err != nil {
		return Result{}, err
	}
	defer c.touch(mapKey{workspace, language.Server})
	return c.manager.Query(ctx, id, request)
}

func (c *CodeMap) language(path string) (Language, error) {
	ext := strings.ToLower(filepath.Ext(path))
	index := slices.IndexFunc(c.config.Languages, func(l Language) bool {
		_, ok := l.LanguageIDs[ext]
		return ok
	})
	if index < 0 {
		return Language{}, fmt.Errorf("%w: no language server is known for %s", ErrUnsupported, path)
	}
	return c.config.Languages[index], nil
}

func (c *CodeMap) ensure(ctx context.Context, workspace string, language Language) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := mapKey{workspace, language.Server}
	if mapped := c.servers[key]; mapped != nil {
		if server, err := c.manager.Snapshot(mapped.id); err == nil && server.State == "running" {
			mapped.lastUsed = c.config.Now()
			return mapped.id, nil
		}
		delete(c.servers, key)
		c.manager.forget(mapped.id)
	}
	executable, err := c.config.Find(language.Server)
	if err != nil {
		return "", fmt.Errorf("%w: the %s language server (%s) is not installed", ErrUnavailable, language.Name, language.Server)
	}
	c.makeRoom(ctx, workspace)
	c.starts++
	extensions := slices.Sorted(maps.Keys(language.LanguageIDs))
	server, err := c.manager.Start(ctx, StartRequest{RequestID: "code-map-" + strconv.FormatUint(c.starts, 10),
		Workspace: workspace, Argv: append([]string{executable}, language.Args...),
		LanguageID: language.LanguageIDs[extensions[0]], LanguageIDs: language.LanguageIDs,
		Initialization: language.Initialization, ServerStatus: language.ServerStatus})
	if err != nil {
		if server.ID != "" {
			c.stop(context.WithoutCancel(ctx), server.ID)
		}
		return "", fmt.Errorf("start the %s language server: %w", language.Name, err)
	}
	c.servers[key] = &mappedServer{id: server.ID, lastUsed: c.config.Now()}
	return server.ID, nil
}

func (c *CodeMap) makeRoom(ctx context.Context, workspace string) {
	for c.config.PerWorkspace > 0 {
		var oldest mapKey
		count := 0
		for key, mapped := range c.servers {
			if key.workspace != workspace {
				continue
			}
			if previous := c.servers[oldest]; count == 0 || mapped.lastUsed.Before(previous.lastUsed) ||
				mapped.lastUsed.Equal(previous.lastUsed) && key.server < oldest.server {
				oldest = key
			}
			count++
		}
		if count < c.config.PerWorkspace {
			return
		}
		mapped := c.servers[oldest]
		delete(c.servers, oldest)
		c.stop(ctx, mapped.id)
	}
}

func (c *CodeMap) touch(key mapKey) {
	c.mu.Lock()
	if mapped := c.servers[key]; mapped != nil {
		mapped.lastUsed = c.config.Now()
	}
	c.mu.Unlock()
}

func (c *CodeMap) Reap(ctx context.Context) {
	c.mu.Lock()
	now := c.config.Now()
	var ended []string
	for key, mapped := range c.servers {
		server, err := c.manager.Snapshot(mapped.id)
		if err != nil || server.State != "running" || now.Sub(mapped.lastUsed) >= c.config.Idle {
			ended = append(ended, mapped.id)
			delete(c.servers, key)
		}
	}
	c.mu.Unlock()
	for _, id := range ended {
		c.stop(ctx, id)
	}
}

func (c *CodeMap) stop(ctx context.Context, id string) {
	_ = c.manager.Stop(ctx, id)
	c.manager.forget(id)
}
