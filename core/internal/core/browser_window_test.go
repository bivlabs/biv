package core

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/browser"
)

func TestBrowserVisibleSelection(t *testing.T) {
	for _, tc := range []struct {
		name    string
		run     Request
		visible bool
	}{
		{"legacy", Request{}, false},
		{"attended", Request{Loop: LoopRequest{Version: 1}}, true},
		{"unattended", Request{Loop: LoopRequest{Version: 1}, Unattended: true}, false},
		{"agent", Request{Loop: LoopRequest{Version: 1}, AgentClient: true}, false},
	} {
		dev := browser.OpenRequest{Dev: true, URL: "http://localhost:8000"}
		local := browser.OpenRequest{HTML: "<p>offline</p>"}
		public := browser.OpenRequest{URL: "https://example.org"}
		if visiblePage(tc.run, dev) != tc.visible || visiblePage(tc.run, local) != tc.visible || visiblePage(tc.run, public) {
			t.Errorf("%s: unexpected visibility for dev, local, or public", tc.name)
		}
	}
}

func TestBrowserProfileAndHelperAreInShellSecretsAndProtectedPaths(t *testing.T) {
	data := t.TempDir()
	e := Engine{config: Config{Directory: data}}
	executor := e.workspaceTools(t.TempDir())
	for _, dir := range []string{filepath.Join(data, "browser", "biv"), filepath.Join(data, "helper")} {
		if !slices.Contains(executor.Secrets, dir) || !slices.Contains(executor.Protected, dir) {
			t.Errorf("%q absent from Secrets %v or Protected %v", dir, executor.Secrets, executor.Protected)
		}
	}
}
