//go:build browser_live

package browser

import (
	"context"
	"strings"
	"testing"
)

func TestMaskStyleHidesCodeAndCardPixelsInNewDocumentsAndFrames(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	m := liveManager(t)
	t.Cleanup(func() { _ = m.Close() })
	ctx, _ := openPage(t, m, OpenRequest{HTML: "<body></body>"})
	err := m.action(ctx, "/fixture", "run-1", func(ctx context.Context, p *Page) error {
		if err := p.conn.call(ctx, p.session, "Emulation.setScriptExecutionDisabled", map[string]any{"value": false}, nil); err != nil {
			return err
		}
		const html = `<body><input autocomplete="ONE-TIME-CODE" value="VALUE">
<iframe srcdoc='<input autocomplete="section-a billing cc-number" value="VALUE">'></iframe></body>`
		picture := func(value string) (string, error) {
			if err := p.setContent(ctx, strings.ReplaceAll(html, "VALUE", value)); err != nil {
				return "", err
			}
			shot, err := p.shoot(ctx, ShotRequest{Kind: "viewport", Scale: 1}, true)
			return shot.SHA256, err
		}
		visible, err := picture("MMMMMMMM")
		if err != nil {
			return err
		}
		if err := installMaskStyle(ctx, p.conn, p.session); err != nil {
			return err
		}
		full, err := picture("MMMMMMMM")
		if err != nil {
			return err
		}
		empty, err := picture("")
		if err == nil && (full != empty || full == visible) {
			t.Error("mask did not hide both fields' painted values")
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
