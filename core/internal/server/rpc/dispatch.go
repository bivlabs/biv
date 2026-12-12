package rpc

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/bivlabs/biv/core/internal/buildinfo"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/protocol"
)

type Handler func(ctx context.Context, caller control.Principal, params json.RawMessage) (json.RawMessage, *protocol.Error)

type notificationStream interface {
	wake() <-chan struct{}
	next() ([]byte, bool)
	detach()
}

type requestCallKey struct{}
type decisionSocketKey struct{}

func decisionMethod(name string) bool {
	return name == "approval/decideProtected" || name == protocol.MemoryEraseConfirmMethod
}

type requestCall struct {
	id               string
	disconnect, stop context.CancelFunc
	mu               sync.Mutex
	finished         bool
	stream           notificationStream
}

func (c *requestCall) offer(s notificationStream) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.finished || c.stream != nil {
		return false
	}
	c.stream = s
	return true
}

func (c *requestCall) finish() notificationStream {
	c.stop()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.finished = true
	s := c.stream
	c.stream = nil
	return s
}

func (c *requestCall) cancel() {
	if s := c.finish(); s != nil {
		s.detach()
	}
}

func (s *Server) Register(method string, handler Handler) error {
	spec, ok := protocol.Lookup(method)
	if !ok || spec.Kind != protocol.Request || spec.Group == protocol.GroupAdmin ||
		method == "session/initialize" || handler == nil || s.methods[method] != nil {
		return fmt.Errorf("cannot register RPC method %q", method)
	}
	s.methods[method] = handler
	return nil
}

func invalid(message string) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeInvalidRequest, Message: message}
}

func (s *Server) initialize(ctx context.Context, m protocol.Message) (control.Principal, context.Context, protocol.Message) {
	var caller control.Principal
	reply := protocol.Message{ID: m.ID}
	var hello protocol.InitializeParams
	switch {
	case m.Kind() != protocol.KindRequest || m.Method != "session/initialize":
		reply.Error = invalid("First send a session/initialize request")
	case json.Unmarshal(m.Params, &hello) != nil:
		reply.Error = &protocol.Error{Code: protocol.CodeInvalidParams, Message: "Invalid initialization parameters"}
	default:
		var err error
		var pair *control.Pairing
		if strings.HasPrefix(hello.Credential, "decision:") {
			if hello.Protocol != protocol.Version {
				reply.Error = invalid("Decision pairing unavailable")
				break
			}
			caller, pair, err = s.store.AuthenticateDecision(ctx, hello.Credential)
		} else {
			caller, err = s.store.Authenticate(hello.Credential)
		}
		switch {
		case err != nil:
			reply.Error = &protocol.Error{Code: protocol.CodeBiv, Message: "A valid client credential is required"}
		case !caller.OwnerScope():
			reply.Error = &protocol.Error{Code: protocol.CodeBiv, Message: "Workspace-scoped clients still use HTTP."}
		case hello.Protocol != protocol.Version:
			reply.Error = &protocol.Error{Code: protocol.CodeBiv, Message: "Unsupported protocol version",
				Data: &protocol.ErrorData{Kind: protocol.ErrUnsupportedVersion}}
		default:
			var language string
			if s.language != nil {
				language, err = s.language.Current(ctx)
				if err != nil {
					reply.Error = &protocol.Error{Code: protocol.CodeInternal, Message: "Could not read language preference"}
					break
				}
			}
			ctx = service.WithPrivateValues(service.WithAttendanceConnection(ctx, caller))
			service.EnablePairing(ctx, pair)
			if pair != nil {
				ctx = context.WithValue(ctx, decisionSocketKey{}, true)
			}
			ctx = service.WithPreviewPresenter(ctx, caller)
			reply.Result, err = json.Marshal(protocol.InitializeResult{Language: language, Protocol: protocol.Version,
				Engine: protocol.EngineInfo{Version: buildinfo.Version()}, Features: protocol.CommonFeatures(protocol.Features, hello.Features), Incarnation: s.incarnation,
				PicturesLocal: s.pictures != nil && s.pictures.On()})
			if err != nil {
				reply.Error = &protocol.Error{Code: protocol.CodeInternal, Message: "Could not initialize"}
			}
		}
	}
	return caller, ctx, reply
}
