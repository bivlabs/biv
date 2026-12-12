package service

import (
	"context"
	"errors"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/lsp"
)

type loopCodeSelection struct {
	CodeMap    bool
	LSPServers []string
	Fallback   error
}

type loopCodeReason string

const loopCodeNotInstalled loopCodeReason = "not_installed"

const loopRenameByText = lsp.RenameByText

func (r loopCodeReason) Error() string { return string(r) }
func (r loopCodeReason) Unwrap() error { return lsp.ErrUnavailable }

func selectLoopCode(ctx context.Context, e *core.Engine, req core.Request) loopCodeSelection {
	files, scanErr := lsp.SourceFiles(ctx, req.Workspace, core.WorkspaceEntryLimit)
	if err := ctx.Err(); err != nil {
		return loopCodeSelection{Fallback: err}
	}
	var selected loopCodeSelection
	for _, server := range e.LSP.List() {
		if server.State != "running" || server.Request.Workspace != req.Workspace {
			continue
		}
		for ext := range files {
			if lsp.ServesExtension(server.Request, ext) {
				selected.LSPServers = append(selected.LSPServers, server.ID)
				break
			}
		}
	}
	known, installed := false, false
	for _, language := range e.CodeMap.Languages() {
		for _, ext := range language.Extensions {
			if _, ok := files[ext]; ok {
				known = true
				installed = installed || language.Installed
				break
			}
		}
	}
	selected.CodeMap = req.AllowExec && installed
	switch {
	case ctx.Err() != nil:
		return loopCodeSelection{Fallback: ctx.Err()}
	case selected.CodeMap || len(selected.LSPServers) != 0:
	case known && !installed:
		selected.Fallback = loopCodeNotInstalled
	case known:
		selected.Fallback = lsp.ErrUnavailable
	case scanErr != nil:
		selected.Fallback = scanErr
	default:
		selected.Fallback = lsp.ErrUnsupported
	}
	return selected
}

func (s loopCodeSelection) instructions() string {
	var text string
	if errors.Is(s.Fallback, loopCodeNotInstalled) {
		text = "\n\nCode map: " + string(loopCodeNotInstalled) + ". Use text search instead."
	}
	if errors.Is(s.Fallback, lsp.ErrUnavailable) {
		text += "\n\nRenaming code (" + loopRenameByText + "): no language server here can follow what a code name refers to. " +
			"When the person asks to rename one across files, first tell them in one line that you are renaming by matching its text, " +
			"because nothing here can follow what the name refers to. Then find each match with search, read it, and change it " +
			"with edit_file only where it is that name, not a comment, a string or another thing spelled the same. " +
			"In your answer, say what you could not verify. Never replace it across files with one command or script."
	}
	return text
}
