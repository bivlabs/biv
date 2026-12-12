package protocol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

const MaxMessageBytes = 1 << 20

const (
	CodeParse          = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternal       = -32603
	CodeBiv            = -32001
)

type ErrorKind string

const (
	ErrRefused            ErrorKind = "refused"
	ErrNotFound           ErrorKind = "not_found"
	ErrAlreadyDecided     ErrorKind = "already_decided"
	ErrConflict           ErrorKind = "conflict"
	ErrLimitReached       ErrorKind = "limit_reached"
	ErrSignedOut          ErrorKind = "signed_out"
	ErrCancelled          ErrorKind = "cancelled"
	ErrTooLarge           ErrorKind = "too_large"
	ErrUnsupportedVersion ErrorKind = "unsupported_version"
)

type Error struct {
	Code    int        `json:"code"`
	Message string     `json:"message"`
	Data    *ErrorData `json:"data,omitempty"`
}

type ErrorData struct {
	Kind     ErrorKind     `json:"kind"`
	Message  string        `json:"message,omitempty"`
	Display  *Display      `json:"display,omitempty"`
	Approval *Approval     `json:"approval,omitempty"`
	Question *Question     `json:"question,omitempty"`
	Route    *RouteReport  `json:"route,omitempty"`
	Delivery SteerDelivery `json:"delivery,omitempty" wirevalues:"[\"not_taken\",\"not_now\"]"`
}

func (e *Error) Error() string {
	if e.Data != nil {
		return fmt.Sprintf("%d %s: %s", e.Code, e.Data.Kind, e.Message)
	}
	return fmt.Sprintf("%d: %s", e.Code, e.Message)
}

type MessageKind int

const (
	KindRequest MessageKind = iota + 1
	KindNotification
	KindResponse
)

type Message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      string          `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

func (m Message) Kind() MessageKind {
	switch {
	case m.Method != "" && m.ID != "":
		return KindRequest
	case m.Method != "":
		return KindNotification
	default:
		return KindResponse
	}
}

type wire struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	Result  json.RawMessage `json:"result"`
	Error   *Error          `json:"error"`
}

func Decode(line []byte) (Message, *Error) {
	line = bytes.TrimRight(line, "\r\n")
	if len(line)+1 > MaxMessageBytes {
		return Message{}, invalid(ErrTooLarge, "message exceeds %d bytes", MaxMessageBytes)
	}
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		return Message{}, &Error{Code: CodeInvalidRequest, Message: "batch requests are not supported"}
	}
	var w wire
	if err := json.Unmarshal(trimmed, &w); err != nil {
		return Message{}, &Error{Code: CodeParse, Message: "not a JSON object"}
	}
	if w.JSONRPC != "2.0" {
		return Message{}, &Error{Code: CodeInvalidRequest, Message: `jsonrpc must be "2.0"`}
	}
	m := Message{JSONRPC: w.JSONRPC, Method: w.Method, Params: w.Params, Result: w.Result, Error: w.Error}
	if len(w.ID) > 0 {
		if err := json.Unmarshal(w.ID, &m.ID); err != nil || m.ID == "" {
			return Message{}, &Error{Code: CodeInvalidRequest, Message: "id must be a non-empty string"}
		}
	}
	if strings.HasPrefix(m.Method, "rpc.") {
		return Message{}, &Error{Code: CodeInvalidRequest, Message: "rpc. methods are reserved"}
	}
	if m.Method == "" {
		if m.ID == "" || (m.Result == nil) == (m.Error == nil) {
			return Message{}, &Error{Code: CodeInvalidRequest, Message: "a response needs an id and exactly one of result and error"}
		}
	} else if m.Result != nil || m.Error != nil {
		return Message{}, &Error{Code: CodeInvalidRequest, Message: "a request carries no result or error"}
	}
	return m, nil
}

func Encode(m Message) ([]byte, error) {
	m.JSONRPC = "2.0"
	data, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	if len(data)+1 > MaxMessageBytes {
		return nil, invalid(ErrTooLarge, "message exceeds %d bytes", MaxMessageBytes)
	}
	return append(data, '\n'), nil
}

func invalid(kind ErrorKind, format string, args ...any) *Error {
	return &Error{Code: CodeInvalidRequest, Message: fmt.Sprintf(format, args...), Data: &ErrorData{Kind: kind}}
}
