package control

import "context"

func (p Principal) Commit(ctx context.Context, write func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.store == nil || p.entry == nil {
		return ErrUnauthorized
	}
	p.store.mu.Lock()
	defer p.store.mu.Unlock()
	if err := p.store.live(p.entry); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return write()
}
