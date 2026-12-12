package screen

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
)

type exportReadablePeer struct {
	historyPeer
	params []p.ThreadExportParams
	masked *p.ExportMasked
}

func (c *exportReadablePeer) ExportThread(_ context.Context, q p.ThreadExportParams) (p.ThreadExportResult, error) {
	c.params = append(c.params, q)
	return p.ThreadExportResult{Blob: "export-bytes", Masked: c.masked}, nil
}

func TestExportIsReadable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, _ := historyFixture(t, "en")
		masked := &p.ExportMasked{Secrets: 2, HomePaths: 1}
		peer := &exportReadablePeer{masked: masked}
		m.threads, m.options.Thread = peer, "fresh"
		m.Update(tea.PasteMsg{Content: "/export"})
		finishKey(t, m, tea.KeyEnter, false)
		entries, err := os.ReadDir(m.folder)
		if err != nil || len(entries) != 1 || len(peer.params) != 1 {
			t.Fatal("expected one export", entries, err, peer.params)
		}
		name := entries[0].Name()
		data, err := os.ReadFile(filepath.Join(m.folder, name))
		if err != nil || string(data) != "{\"text\":\"hello\"}\n" || filepath.Ext(name) != ".md" ||
			peer.params[0] != (p.ThreadExportParams{Thread: "fresh", Format: p.ExportReadable}) {
			t.Fatal("wrong export", name, err, peer.params)
		}
		if m.notice != exportNotice(m, name, masked) {
			t.Fatal("wrong notice", m.notice)
		}
	})
}

func TestExportNoticeRendersEveryClauseInBothLanguages(t *testing.T) {
	synctest.Test(t, exportNoticeClauses)
}

func exportNoticeClauses(t *testing.T) {
	for _, lang := range []string{"en", "ko"} {
		m, _ := historyFixture(t, lang)
		today := exportNotice(m, "f.md", nil)
		rendered := map[string]string{}
		for _, tc := range []struct {
			name   string
			masked *p.ExportMasked
			count  string
		}{
			{"absent", nil, ""},
			{"none", &p.ExportMasked{}, ""},
			{"secrets", &p.ExportMasked{Secrets: 7}, "7"},
			{"one secret", &p.ExportMasked{Secrets: 1}, "1"},
			{"home", &p.ExportMasked{HomePaths: 9}, ""},
			{"both", &p.ExportMasked{Secrets: 7, HomePaths: 9}, "7"},
		} {
			notice := exportNotice(m, "f.md", tc.masked)
			rendered[tc.name] = notice
			if strings.Contains(notice, "%!") || !strings.HasPrefix(notice, today) || strings.Contains(notice, "9") ||
				tc.count != "" && !strings.Contains(notice, tc.count) {
				t.Errorf("%s %s: %q", lang, tc.name, notice)
			}
		}
		if !strings.HasSuffix(today, "f.md") || rendered["none"] != today || rendered["home"] == today ||
			rendered["both"] == rendered["secrets"] || rendered["both"] == rendered["home"] {
			t.Errorf("%s: a clause is missing or extra: %q", lang, rendered)
		}
	}
}
