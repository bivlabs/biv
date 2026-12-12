package conn

import (
	"context"

	p "github.com/bivlabs/biv/core/protocol"
)

func (c *Client) MemoryEraseAvailable() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.current != nil && c.decision != nil && c.current == c.decisionTask
}

func (c *Client) PreviewErase(ctx context.Context, ref p.MemoryControlRef) (p.MemoryErasePreview, []p.MemoryControlNote, error) {
	var preview p.MemoryErasePreview
	var list p.MemoryControlList
	w, err := c.memoryWire()
	if err != nil {
		return preview, nil, err
	}
	if err := w.call(ctx, "memory/previewErase", ref, &preview); err != nil {
		return p.MemoryErasePreview{}, nil, err
	}
	if err := w.call(ctx, "memory/listNotes", ref, &list); err != nil {
		return p.MemoryErasePreview{}, nil, err
	}
	c.mu.Lock()
	c.eraseTask = w
	c.mu.Unlock()
	return preview, list.Notes, nil
}

func (c *Client) ListRemembered(ctx context.Context, ref p.MemoryControlRef) ([]p.MemoryControlNote, error) {
	var list p.MemoryControlList
	err := c.memoryCall(ctx, "memory/listRemembered", ref, &list)
	return list.Notes, err
}

func (c *Client) ForgetNote(ctx context.Context, q p.MemoryControlForget) (p.MemoryControlNote, error) {
	var note p.MemoryControlNote
	err := c.memoryCall(ctx, "memory/forgetNote", q, &note)
	return note, err
}

func (c *Client) RestoreNote(ctx context.Context, q p.MemoryControlForget) (p.MemoryControlNote, error) {
	var note p.MemoryControlNote
	err := c.memoryCall(ctx, "memory/restoreNote", q, &note)
	return note, err
}

func (c *Client) KeepNote(ctx context.Context, q p.MemoryControlForget) (p.MemoryControlNote, error) {
	var note p.MemoryControlNote
	err := c.memoryCall(ctx, "memory/keepNote", q, &note)
	return note, err
}

func (c *Client) memoryCall(ctx context.Context, method string, params, result any) error {
	w, err := c.memoryWire()
	if err != nil {
		return err
	}
	return w.call(ctx, method, params, result)
}

func (c *Client) memoryWire() (*wire, error) {
	if !c.cfg.Pairing {
		return nil, ErrPairingRequired
	}
	return c.socket()
}

func (c *Client) ConfirmErase(ctx context.Context, sha256 string) (p.MemoryEraseOutcome, error) {
	c.mu.RLock()
	d := c.decision
	live := d != nil && c.current == c.decisionTask && c.eraseTask == c.current
	c.mu.RUnlock()
	var out p.MemoryEraseOutcome
	if !live {
		return out, ErrPairingRequired
	}
	err := d.call(ctx, p.MemoryEraseConfirmMethod, p.MemoryEraseConfirmation{SHA256: sha256}, &out)
	return out, err
}
