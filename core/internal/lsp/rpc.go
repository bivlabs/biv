package lsp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
)

type envelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

type wireMessage struct {
	envelope
	raw json.RawMessage
}

func (s *session) readLoop(r *bufio.Reader) {
	for {
		raw, err := readFrame(r)
		if err != nil {
			s.fail(fmt.Errorf("read LSP frame: %w", err))
			return
		}
		var msg wireMessage
		if err := json.Unmarshal(raw, &msg.envelope); err != nil || msg.JSONRPC != "2.0" {
			s.fail(fmt.Errorf("%w: malformed JSON-RPC envelope", ErrProtocol))
			return
		}
		msg.raw = raw
		switch {
		case msg.Method != "" && len(msg.ID) > 0:
			if err := s.reply(msg); err != nil {
				s.fail(err)
				return
			}
		case msg.Method != "":
			if msg.Method == "textDocument/publishDiagnostics" {
				if err := s.publish(msg); err != nil {
					s.fail(err)
					return
				}
			} else if msg.Method == "$/progress" || msg.Method == "experimental/serverStatus" {
				s.progress(msg)
			}
		case len(msg.ID) > 0:
			if (msg.Error == nil) == (len(msg.Result) == 0) {
				s.fail(fmt.Errorf("%w: response needs result or error", ErrProtocol))
				return
			}
			s.mu.Lock()
			ch := s.pending[string(msg.ID)]
			delete(s.pending, string(msg.ID))
			s.mu.Unlock()
			if ch != nil {
				ch <- msg
			}
		default:
			s.fail(fmt.Errorf("%w: missing method and id", ErrProtocol))
			return
		}
	}
}

func (s *session) call(ctx context.Context, method string, params any) (wireMessage, error) {
	data, err := json.Marshal(params)
	if err != nil {
		return wireMessage{}, err
	}
	s.mu.Lock()
	s.nextID++
	id := strconv.FormatUint(s.nextID, 10)
	ch := make(chan wireMessage, 1)
	s.pending[id] = ch
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
	}()
	body, err := json.Marshal(envelope{JSONRPC: "2.0", ID: json.RawMessage(id), Method: method, Params: data})
	if err != nil {
		return wireMessage{}, err
	}
	if err = s.write(ctx, body); err != nil {
		return wireMessage{}, err
	}
	select {
	case msg := <-ch:
		if msg.Error != nil {
			return msg, msg.Error
		}
		return msg, nil
	case <-ctx.Done():
		cancelCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeMax)
		defer cancel()
		cancelErr := s.notify(cancelCtx, "$/cancelRequest", struct {
			ID json.RawMessage `json:"id"`
		}{json.RawMessage(id)})
		if cancelErr != nil && s.ctx.Err() == nil {
			return wireMessage{}, fmt.Errorf("%w (cancel delivery: %v)", ctx.Err(), cancelErr)
		}
		return wireMessage{}, ctx.Err()
	case <-s.ctx.Done():
		return wireMessage{}, ErrUnavailable
	}
}

func (s *session) notify(ctx context.Context, method string, params any) error {
	data, err := json.Marshal(params)
	if err != nil {
		return err
	}
	body, err := json.Marshal(envelope{JSONRPC: "2.0", Method: method, Params: data})
	if err != nil {
		return err
	}
	return s.write(ctx, body)
}

func (s *session) reply(msg wireMessage) error {
	response := envelope{JSONRPC: "2.0", ID: msg.ID}
	switch msg.Method {
	case "workspace/applyEdit":
		response.Result = json.RawMessage(`{"applied":false,"failureReason":"read-only LSP client"}`)
	case "workspace/configuration":
		var params struct {
			Items []json.RawMessage `json:"items"`
		}
		if err := json.Unmarshal(msg.Params, &params); err != nil || params.Items == nil {
			response.Error = &RPCError{Code: -32602, Message: "configuration requires items"}
		} else {
			response.Result = append([]byte{'['}, bytes.Repeat([]byte("null,"), len(params.Items))...)
			if len(params.Items) > 0 {
				response.Result = response.Result[:len(response.Result)-1]
			}
			response.Result = append(response.Result, ']')
		}
	case "client/registerCapability":
		var params struct {
			Registrations []struct {
				Method string `json:"method"`
			} `json:"registrations"`
		}
		watching := json.Unmarshal(msg.Params, &params) == nil && len(params.Registrations) > 0
		for _, registration := range params.Registrations {
			watching = watching && registration.Method == "workspace/didChangeWatchedFiles"
		}
		if watching {
			response.Result = json.RawMessage("null")
		} else {
			response.Error = &RPCError{Code: -32601, Message: "only file watching can be registered"}
		}
	case "client/unregisterCapability", "window/workDoneProgress/create":
		response.Result = json.RawMessage("null")
	case "workspace/workspaceFolders":
		folders, err := json.Marshal(s.workspaceFolders())
		if err != nil {
			return err
		}
		response.Result = folders
	case "window/showMessageRequest":
		response.Result = json.RawMessage("null")
	default:
		response.Error = &RPCError{Code: -32601, Message: "method not supported by read-only LSP client"}
	}
	body, err := json.Marshal(response)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(s.ctx, writeMax)
	defer cancel()
	return s.write(ctx, body)
}
