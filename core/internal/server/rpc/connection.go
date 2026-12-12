package rpc

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"sync"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/protocol"
)

func (s *Server) connection(parent context.Context, conn net.Conn) {
	ctx, cancel := context.WithCancel(parent)
	var workers sync.WaitGroup
	workers.Go(func() { <-ctx.Done(); conn.Close() })
	defer func() { cancel(); workers.Wait() }()
	if conn.SetReadDeadline(time.Now().Add(10*time.Second)) != nil {
		return
	}
	reader := bufio.NewReader(conn)
	caller, requests, ok := s.handshake(conn, reader, ctx, cancel, &workers)
	if !ok || conn.SetReadDeadline(time.Time{}) != nil {
		return
	}
	if s.methods["blob/upload"] != nil {
		uploads := newUploadSession(time.Now)
		requests = context.WithValue(requests, uploadSessionKey{}, uploads)
		defer uploads.close()
	}
	in := make(chan frame)
	workers.Go(func() {
		defer close(in)
		for {
			f, err := readFrame(reader)
			if err != nil {
				return
			}
			select {
			case in <- f:
			case <-ctx.Done():
				return
			}
			if f.fault != nil {
				return
			}
		}
	})
	live := make(map[string]*requestCall)
	var active notificationStream
	var ready <-chan struct{}
	defer func() {
		cancel()
		service.ForgetAttendanceBindings(requests)
		if active != nil {
			active.detach()
		}
		for _, call := range live {
			if call != nil {
				call.cancel()
			}
		}
	}()
	results := make(chan protocol.Message)
	for {
		var reply protocol.Message
		var pending notificationStream
		select {
		case <-ctx.Done():
			return
		case <-ready:
			line, ok := active.next()
			if ok && (ctx.Err() != nil || !caller.Valid() || !writeLine(conn, line)) {
				return
			}
			continue
		case reply = <-results:
			if call := live[reply.ID]; call == nil {
				reply.Result = nil
				reply.Error = &protocol.Error{Code: protocol.CodeBiv, Message: "Request cancelled",
					Data: &protocol.ErrorData{Kind: protocol.ErrCancelled, Message: "The request was cancelled."}}
			} else {
				pending = call.finish()
			}
			delete(live, reply.ID)
		case f, open := <-in:
			if !open || !caller.Valid() {
				return
			}
			m := f.message
			reply.ID = m.ID
			_, duplicate := live[m.ID]
			switch {
			case f.fault != nil || duplicate:
				reply.Error = f.fault
				if duplicate {
					reply.Error = invalid("Request ID is already in use")
				}
				writeMessage(conn, reply)
				return
			case m.Kind() == protocol.KindNotification:
				var target protocol.CancelParams
				if m.Method == "request/cancel" && json.Unmarshal(m.Params, &target) == nil {
					if call := live[target.ID]; call != nil {
						call.cancel()
						live[target.ID] = nil
					}
				}
				continue
			case m.Kind() != protocol.KindRequest || m.Method == "session/initialize":
				reply.Error = invalid("Expected a request on an initialized connection")
			case s.methods[m.Method] == nil:
				reply.Error = &protocol.Error{Code: protocol.CodeMethodNotFound, Message: "Method not found"}
			case requests.Value(decisionSocketKey{}) != nil && !decisionMethod(m.Method):
				reply.Error = viewFault(protocol.ErrRefused, "Decision connections can only decide a protected request.")
			case len(live) >= 8:
				reply.Error = &protocol.Error{Code: protocol.CodeBiv, Message: "Too many active requests", Data: &protocol.ErrorData{Kind: protocol.ErrLimitReached}}
			default:
				work, stop := context.WithCancel(requests)
				call := &requestCall{id: m.ID, disconnect: cancel, stop: stop}
				work = context.WithValue(work, requestCallKey{}, call)
				live[m.ID] = call
				workers.Go(func() {
					data, fault := s.methods[m.Method](work, caller, m.Params)
					if fault != nil {
						data = nil
					} else if data == nil {
						data = json.RawMessage("null")
					}
					select {
					case results <- protocol.Message{ID: m.ID, Result: data, Error: fault}:
					case <-ctx.Done():
					}
				})
				continue
			}
		}
		if pending != nil && reply.Error == nil {
			line, err := protocol.Encode(reply)
			if err != nil || ctx.Err() != nil || !caller.Valid() || !writeLine(conn, line) {
				pending.detach()
				return
			}
			if active != nil {
				service.ForgetAttendanceBindings(requests)
				active.detach()
			}
			active, ready = pending, pending.wake()
			continue
		}
		if pending != nil {
			pending.detach()
		}
		if !caller.Valid() || !writeMessage(conn, reply) {
			return
		}
	}
}

func writeLine(conn net.Conn, line []byte) bool {
	if conn.SetWriteDeadline(time.Now().Add(10*time.Second)) != nil {
		return false
	}
	n, err := conn.Write(line)
	return err == nil && n == len(line)
}

func (s *Server) handshake(conn net.Conn, reader *bufio.Reader, ctx context.Context, cancel context.CancelFunc, workers *sync.WaitGroup) (control.Principal, context.Context, bool) {
	f, err := readFrame(reader)
	if err != nil || f.fault != nil {
		if f.fault != nil {
			writeMessage(conn, protocol.Message{Error: f.fault})
		}
		return control.Principal{}, ctx, false
	}
	caller, requests, reply := s.initialize(ctx, f.message)
	if reply.Error != nil {
		writeMessage(conn, reply)
		return control.Principal{}, ctx, false
	}
	workers.Go(func() {
		select {
		case <-caller.Done():
			cancel()
		case <-ctx.Done():
		}
	})
	return caller, requests, caller.Valid() && writeMessage(conn, reply)
}
