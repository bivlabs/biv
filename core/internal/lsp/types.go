package lsp

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

var (
	ErrInvalid     = errors.New("invalid LSP request")
	ErrNotFound    = errors.New("LSP server not found")
	ErrConflict    = errors.New("LSP request conflicts with recorded state")
	ErrClosed      = errors.New("LSP manager is closed")
	ErrUnavailable = errors.New("LSP server is unavailable")
	ErrUnsupported = errors.New("LSP capability is unsupported")
	ErrProtocol    = errors.New("invalid LSP protocol")
	ErrLimit       = errors.New("LSP resource limit exceeded")
)

const (
	maxServers    = 8
	maxDocuments  = 64
	maxDocument   = 1 << 20
	maxHeader     = 8 << 10
	maxBody       = 4 << 20
	initializeMax = 20 * time.Second
	queryMax      = 15 * time.Second
	shutdownMax   = 3 * time.Second
	writeMax      = 2 * time.Second
)

type StartRequest struct {
	RequestID      string            `json:"request_id"`
	Workspace      string            `json:"workspace"`
	Argv           []string          `json:"argv"`
	LanguageID     string            `json:"language_id"`
	LanguageIDs    map[string]string `json:"language_ids,omitempty"`
	Initialization json.RawMessage   `json:"initialization,omitempty"`
	ServerStatus   bool              `json:"server_status,omitempty"`
}

type Server struct {
	ID               string          `json:"id"`
	Request          StartRequest    `json:"request"`
	State            string          `json:"state"`
	PID              int             `json:"pid,omitempty"`
	PositionEncoding string          `json:"position_encoding"`
	Capabilities     json.RawMessage `json:"capabilities"`
	Error            string          `json:"error,omitempty"`
}

type QueryRequest struct {
	Method             string   `json:"method"`
	Path               string   `json:"path"`
	Line               int      `json:"line"`
	Character          int      `json:"character"`
	IncludeDeclaration bool     `json:"include_declaration"`
	NewName            string   `json:"new_name,omitempty"`
	Name               string   `json:"name,omitempty"`
	EndLine            *int     `json:"end_line,omitempty"`
	EndCharacter       *int     `json:"end_character,omitempty"`
	Only               []string `json:"only,omitempty"`
	TabSize            int      `json:"tab_size,omitempty"`
	InsertSpaces       *bool    `json:"insert_spaces,omitempty"`
	Documents          []string `json:"documents,omitempty"`
}

type DocumentSnapshot struct {
	Path        string `json:"path"`
	URI         string `json:"uri"`
	Version     int    `json:"version"`
	SHA256      string `json:"sha256"`
	AfterSHA256 string `json:"after_sha256"`
	Text        string `json:"text"`
	Current     bool   `json:"current"`
}

type Result struct {
	ServerID         string             `json:"server_id"`
	Method           string             `json:"method"`
	Path             string             `json:"path"`
	URI              string             `json:"uri"`
	DocumentVersion  int                `json:"document_version"`
	DocumentSHA256   string             `json:"document_sha256"`
	AfterSHA256      string             `json:"after_sha256"`
	Current          bool               `json:"current"`
	PositionEncoding string             `json:"position_encoding"`
	Source           string             `json:"source"`
	VersionStatus    string             `json:"version_status"`
	Message          json.RawMessage    `json:"message"`
	Payload          json.RawMessage    `json:"payload"`
	Query            *QueryRequest      `json:"query,omitempty"`
	Documents        []DocumentSnapshot `json:"documents,omitempty"`
	Candidates       []EditCandidate    `json:"candidates,omitempty"`
	Loading          bool               `json:"loading,omitempty"`
}

type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	return fmt.Sprintf("LSP error %d: %s", e.Code, e.Message)
}
