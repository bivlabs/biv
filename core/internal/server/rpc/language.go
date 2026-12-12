package rpc

import "sync"

type languageChanges struct {
	mu      sync.Mutex
	pending []string
}

func (c *languageChanges) enqueue(language string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pending = append(c.pending, language)
}

func (c *languageChanges) take() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	pending := c.pending
	c.pending = nil
	return pending
}
