package browser

import (
	"net"
	"sync"
)

type refusingProxy struct {
	mu       sync.Mutex
	listener net.Listener
	done     chan struct{}
	listen   func(string, string) (net.Listener, error)
}

func (p *refusingProxy) address() (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.listener == nil {
		listen := net.Listen
		if p.listen != nil {
			listen = p.listen
		}
		ln, err := listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return "", err
		}
		p.listener, p.done = ln, make(chan struct{})
		go func() {
			defer close(p.done)
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				_ = conn.Close()
			}
		}()
	}
	return p.listener.Addr().String(), nil
}

func (p *refusingProxy) close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.listener == nil {
		return nil
	}
	err := p.listener.Close()
	<-p.done
	p.listener = nil
	return err
}
