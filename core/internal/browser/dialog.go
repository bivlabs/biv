package browser

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

type publicDialog struct {
	Origin, Kind, Message string
	ID                    int
}

func authenticationHint(required bool) string {
	if !required {
		return ""
	}
	return "This website needs authentication. Use browser_handoff to ask the user to finish it in the Biv window."
}

func (p *Page) captureDialog(e packet) (bool, error) {
	if p.authorized == "" || e.SessionID != p.mainSession() {
		return false, nil
	}
	var value struct{ URL, Type, Message string }
	if err := json.Unmarshal(e.Params, &value); err != nil {
		return false, err
	}
	if siteOrigin(value.URL) != p.authorized {
		return false, nil
	}
	p.ev.Lock()
	defer p.ev.Unlock()
	p.dialog.ID++
	p.dialog.Origin, p.dialog.Kind = p.authorized, value.Type
	message := []rune(value.Message)
	p.dialog.Message = string(message[:min(1024, len(message))])
	if p.interrupt != nil {
		p.interrupt()
	}
	return true, nil
}

func (p *Page) pendingDialog() publicDialog {
	p.ev.Lock()
	defer p.ev.Unlock()
	return p.dialog
}

func (p *Page) dialogSnapshot(d publicDialog) Snapshot {
	gen := 1
	if p.snap != nil {
		gen = p.snap.gen + 1
	}
	p.snap = &snapshotState{gen: gen}
	body := fmt.Sprintf("Page %s dialog (untrusted text): %s\nUse browser_act with dialog_accept or dialog_dismiss.", d.Kind, d.Message)
	return Snapshot{Generation: gen, URL: d.Origin, Tree: body, Lines: strings.Count(body, "\n") + 1, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(body)))}
}

func (p *Page) answerDialog(ctx context.Context, req ActRequest) error {
	d := p.pendingDialog()
	if d.Origin == "" || req.Checked == nil || req.Checked.Document != fmt.Sprintf("dialog-%d", d.ID) {
		return errors.New("the page dialog changed")
	}
	if err := p.conn.call(ctx, p.session, "Page.handleJavaScriptDialog", map[string]any{"accept": req.Action == "dialog_accept"}, nil); err != nil {
		return err
	}
	p.ev.Lock()
	if p.dialog.ID == d.ID {
		p.dialog.Origin = ""
	}
	p.ev.Unlock()
	return nil
}
