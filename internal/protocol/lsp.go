package protocol

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

type LSPStartRequest struct {
	RequestID  string   `json:"request_id"`
	Workspace  string   `json:"workspace"`
	Argv       []string `json:"argv"`
	LanguageID string   `json:"language_id"`
}

type LSPServer struct {
	ID               string          `json:"id"`
	Request          LSPStartRequest `json:"request"`
	State            string          `json:"state"`
	PID              int             `json:"pid,omitempty"`
	PositionEncoding string          `json:"position_encoding"`
	Capabilities     json.RawMessage `json:"capabilities"`
	Error            string          `json:"error,omitempty"`
	raw              json.RawMessage
}

func (s *LSPServer) UnmarshalJSON(data []byte) error {
	type fields LSPServer
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("%w: language server: %v", ErrProtocol, err)
	}
	if ValidateID(value.ID) != nil || value.Request.RequestID == "" || value.Request.LanguageID == "" ||
		(DraftKey{Workspace: value.Request.Workspace}).Validate() != nil || len(value.Request.Argv) == 0 ||
		value.Request.Argv[0] == "" || value.PositionEncoding != "utf-16" ||
		len(value.Capabilities) == 0 {
		return fmt.Errorf("%w: invalid language server record", ErrProtocol)
	}
	switch value.State {
	case "starting", "running", "stopped", "failed":
	default:
		return fmt.Errorf("%w: unknown language server state", ErrProtocol)
	}
	if value.State == "running" && (value.PID <= 0 || value.Error != "") {
		return fmt.Errorf("%w: invalid running language server", ErrProtocol)
	}
	*s = LSPServer(value)
	s.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (s LSPServer) MarshalJSON() ([]byte, error) {
	if len(s.raw) == 0 {
		return nil, fmt.Errorf("%w: missing original language server record", ErrProtocol)
	}
	return s.raw, nil
}

type LSPQueryRequest struct {
	Method             string   `json:"method"`
	Path               string   `json:"path"`
	Line               int      `json:"line"`
	Character          int      `json:"character"`
	IncludeDeclaration bool     `json:"include_declaration"`
	NewName            string   `json:"new_name,omitempty"`
	EndLine            *int     `json:"end_line,omitempty"`
	EndCharacter       *int     `json:"end_character,omitempty"`
	Only               []string `json:"only,omitempty"`
	TabSize            int      `json:"tab_size,omitempty"`
	InsertSpaces       *bool    `json:"insert_spaces,omitempty"`
	Documents          []string `json:"documents,omitempty"`
}

func (q LSPQueryRequest) ProposesEdits() bool {
	return q.Method == "rename" || q.Method == "code_action" || q.Method == "formatting" || q.Method == "completion"
}

func (q LSPQueryRequest) Validate() error {
	switch q.Method {
	case "definition", "references", "diagnostics", "rename", "code_action", "formatting", "completion":
	default:
		return fmt.Errorf("%w: unsupported LSP method", ErrInvalid)
	}
	if !filepath.IsLocal(q.Path) || filepath.Clean(q.Path) != q.Path || q.Path == "." ||
		strings.ContainsRune(q.Path, 0) || !utf8.ValidString(q.Path) || q.Line < 0 || q.Character < 0 {
		return fmt.Errorf("%w: LSP requires a clean relative path and zero-based UTF-16 position", ErrInvalid)
	}
	if q.Method == "rename" {
		if q.NewName == "" || len(q.NewName) > 256 || !utf8.ValidString(q.NewName) || strings.IndexFunc(q.NewName, unicode.IsControl) >= 0 {
			return fmt.Errorf("%w: rename requires a nonempty name of at most 256 UTF-8 bytes", ErrInvalid)
		}
	} else if q.NewName != "" {
		return fmt.Errorf("%w: new_name belongs to rename", ErrInvalid)
	}
	if q.Method == "code_action" {
		if (q.EndLine == nil) != (q.EndCharacter == nil) || len(q.Only) > 32 {
			return fmt.Errorf("%w: code_action needs paired range end fields and at most 32 kinds", ErrInvalid)
		}
		if q.EndLine != nil && (*q.EndLine < q.Line || *q.EndCharacter < 0 || *q.EndLine == q.Line && *q.EndCharacter < q.Character) {
			return fmt.Errorf("%w: invalid code action range", ErrInvalid)
		}
		for _, kind := range q.Only {
			if len(kind) > 128 || !utf8.ValidString(kind) || strings.IndexFunc(kind, unicode.IsControl) >= 0 {
				return fmt.Errorf("%w: invalid code action kind", ErrInvalid)
			}
		}
	} else if q.EndLine != nil || q.EndCharacter != nil || len(q.Only) > 0 {
		return fmt.Errorf("%w: range/only belong to code_action", ErrInvalid)
	}
	if q.Method == "formatting" {
		if q.TabSize < 0 || q.TabSize > 1024 || q.Line != 0 || q.Character != 0 {
			return fmt.Errorf("%w: invalid formatting options", ErrInvalid)
		}
	} else if q.TabSize != 0 || q.InsertSpaces != nil {
		return fmt.Errorf("%w: formatting options belong to formatting", ErrInvalid)
	}
	if !q.ProposesEdits() && len(q.Documents) != 0 || len(q.Documents) > 64 || q.ProposesEdits() && q.IncludeDeclaration {
		return fmt.Errorf("%w: invalid advanced LSP options", ErrInvalid)
	}
	for _, path := range q.Documents {
		if !(LSPQueryRequest{Method: "definition", Path: path}).validPath() {
			return fmt.Errorf("%w: invalid extra document path", ErrInvalid)
		}
	}
	return nil
}

func (q LSPQueryRequest) validPath() bool {
	return filepath.IsLocal(q.Path) && filepath.Clean(q.Path) == q.Path && q.Path != "." &&
		!strings.ContainsRune(q.Path, 0) && utf8.ValidString(q.Path)
}

type LSPResult struct {
	ServerID         string                `json:"server_id"`
	Method           string                `json:"method"`
	Path             string                `json:"path"`
	URI              string                `json:"uri"`
	DocumentVersion  int                   `json:"document_version"`
	DocumentSHA256   string                `json:"document_sha256"`
	AfterSHA256      string                `json:"after_sha256"`
	Current          bool                  `json:"current"`
	PositionEncoding string                `json:"position_encoding"`
	Source           string                `json:"source"`
	VersionStatus    string                `json:"version_status"`
	Message          json.RawMessage       `json:"message"`
	Payload          json.RawMessage       `json:"payload"`
	Query            *LSPQueryRequest      `json:"query,omitempty"`
	Documents        []LSPDocumentSnapshot `json:"documents,omitempty"`
	Candidates       []LSPEditCandidate    `json:"candidates,omitempty"`
	raw              json.RawMessage
}

func (r *LSPResult) UnmarshalJSON(data []byte) error {
	type fields LSPResult
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("%w: language result: %v", ErrProtocol, err)
	}
	hash, hashErr := hex.DecodeString(value.DocumentSHA256)
	after, afterErr := hex.DecodeString(value.AfterSHA256)
	if ValidateID(value.ServerID) != nil || value.DocumentVersion < 1 || value.PositionEncoding != "utf-16" ||
		value.URI == "" || hashErr != nil || len(hash) != 32 ||
		value.AfterSHA256 != "" && (afterErr != nil || len(after) != 32) {
		return fmt.Errorf("%w: invalid language result identity", ErrProtocol)
	}
	switch value.Source {
	case "response", "push", "pull":
	default:
		return fmt.Errorf("%w: unknown language result source", ErrProtocol)
	}
	switch value.VersionStatus {
	case "matched", "unversioned", "stale":
	default:
		return fmt.Errorf("%w: unknown language result version status", ErrProtocol)
	}
	if value.Current && (value.VersionStatus != "matched" ||
		!strings.EqualFold(value.DocumentSHA256, value.AfterSHA256) || len(value.Message) == 0 || string(value.Message) == "null") {
		return fmt.Errorf("%w: current LSP result lacks matching version, hashes or message", ErrProtocol)
	}
	if err := validateLSPCandidates(LSPResult(value)); err != nil {
		return err
	}
	*r = LSPResult(value)
	r.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (r LSPResult) MarshalJSON() ([]byte, error) {
	if len(r.raw) == 0 {
		return nil, fmt.Errorf("%w: missing original language result", ErrProtocol)
	}
	return r.raw, nil
}

type LSPQueryReply struct {
	Result LSPResult `json:"result"`
	Error  string    `json:"error,omitempty"`
	raw    json.RawMessage
}

func (r *LSPQueryReply) UnmarshalJSON(data []byte) error {
	type fields LSPQueryReply
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("%w: language reply: %v", ErrProtocol, err)
	}
	if value.Result.Current && value.Error != "" {
		return fmt.Errorf("%w: failed LSP reply cannot be current", ErrProtocol)
	}
	*r = LSPQueryReply(value)
	r.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (r LSPQueryReply) MarshalJSON() ([]byte, error) {
	if len(r.raw) == 0 {
		return nil, fmt.Errorf("%w: missing original language reply", ErrProtocol)
	}
	return r.raw, nil
}
