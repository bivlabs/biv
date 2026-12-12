package service

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	p "github.com/bivlabs/biv/core/protocol"
)

func ExportReadable(ctx context.Context, s *Threads, who control.Principal, cut ThreadCut) ([]string, p.ExportMasked, error) {
	var masked p.ExportMasked
	if err := exportAccess(s, who, cut); err != nil {
		return nil, masked, err
	}
	if len(cut.Runs) == 0 {
		return []string{}, masked, ctx.Err()
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, masked, fmt.Errorf("find the home folder to shorten: %w", err)
	}
	out := &exportParts{}
	stream, err := PrepareExport(s.Engine, cut.Runs, core.SessionID(cut.thread), "markdown", out)
	if err != nil {
		return nil, masked, err
	}
	if err := stream(ctx, exportFlush(ctx, s)); err != nil {
		return nil, masked, err
	}
	parts := make([]string, len(out.parts))
	for i, part := range out.parts {
		text, n := exportShortenHome(part.String(), home)
		masked.HomePaths += n
		text, n = memory.MaskSecrets(text)
		masked.Secrets += n
		parts[i] = text
	}
	return parts, masked, ctx.Err()
}

type exportParts struct{ parts []*bytes.Buffer }

func (e *exportParts) Write(b []byte) (int, error) {
	if len(e.parts) == 0 {
		e.nextRun()
	}
	return e.parts[len(e.parts)-1].Write(b)
}

func (e *exportParts) nextRun() { e.parts = append(e.parts, &bytes.Buffer{}) }

func exportShortenHome(text, home string) (string, int) {
	home = filepath.Clean(home)
	if !filepath.IsAbs(home) || home == string(filepath.Separator) {
		return text, 0
	}
	resolved, err := filepath.EvalSymlinks(home)
	if err != nil {
		resolved = home
	}
	spellings := exportHomeSpellings(home, resolved)
	for i, s := range spellings {
		spellings[i] = regexp.QuoteMeta(s)
	}
	at := regexp.MustCompile(`(?:` + strings.Join(spellings, "|") + `)(/|$|[^A-Za-z0-9._-])`)
	n := len(at.FindAllStringIndex(text, -1))
	if n == 0 {
		return text, 0
	}
	return at.ReplaceAllString(text, "~${1}"), n
}

func exportHomeSpellings(home, resolved string) []string {
	const data = "/System/Volumes/Data"
	var spellings []string
	for _, s := range []string{home, filepath.Clean(resolved)} {
		s = strings.TrimPrefix(s, data)
		spellings = append(spellings, s, data+s)
	}
	slices.SortFunc(spellings, func(a, b string) int {
		if n := len(b) - len(a); n != 0 {
			return n
		}
		return strings.Compare(a, b)
	})
	return slices.Compact(spellings)
}
