package service

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/lsp"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func TestOrdinaryTurnRenameByIdentityOrByText(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	ws, err := filepath.EvalSymlinks(t.TempDir())
	storagecheck.OK(t, err)
	storagecheck.OK(t, os.WriteFile(filepath.Join(ws, "example.go"), []byte("package example\nconst Value = 42\n"), 0600))
	b := &codeOfferBackend{offer: make(chan []string, 1)}
	e, err := activefixture.New(t, ctx, core.Config{Directory: t.TempDir(), Credentials: b,
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: b}})
	storagecheck.OK(t, err)
	defer func() { storagecheck.OK(t, e.Close()) }()
	for _, installed := range []bool{true, false} {
		e.CodeMap = lsp.NewCodeMap(e.LSP, lsp.CodeMapConfig{Languages: lsp.DefaultLanguages, Now: time.Now,
			Find: func(name string) (string, error) {
				if installed && name == "gopls" {
					return filepath.Join(t.TempDir(), "gopls"), nil
				}
				return "", os.ErrNotExist
			}})
		req := admitOfferTurn(t, ctx, NewThreads(e, present.English), ws, "write")[0].Run.Request
		names := b.firstOffer(t)
		if !req.AllowWrite || req.CodeMap != installed || slices.Contains(names, "rename_symbol") != installed ||
			strings.Contains(req.Instructions, loopRenameByText) == installed {
			t.Fatalf("installed=%t: write %t, map %t, tools %v, rename by text %t", installed, req.AllowWrite, req.CodeMap,
				names, strings.Contains(req.Instructions, loopRenameByText))
		}
	}
}
