package rpc

import (
	"context"
	"net"
	"path/filepath"
	"sync"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/service"
)

func Socket(directory string) string { return filepath.Join(directory, "core-rpc.sock") }

type Server struct {
	preview     *service.Threads
	language    *service.Language
	pictures    *service.PicturesLocal
	store       *control.Store
	incarnation string
	methods     map[string]Handler
}

func New(store *control.Store, incarnation string) *Server {
	return &Server{store: store, incarnation: incarnation, methods: make(map[string]Handler)}
}

func (s *Server) Serve(parent context.Context, listener net.Listener) error {
	ctx, cancel := context.WithCancel(parent)
	var workers sync.WaitGroup
	workers.Go(func() {
		<-ctx.Done()
		listener.Close()
	})
	defer func() { cancel(); workers.Wait() }()
	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		workers.Go(func() { s.connection(ctx, conn) })
	}
}
