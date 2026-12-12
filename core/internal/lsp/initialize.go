package lsp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
)

type capabilities struct {
	PositionEncoding        string          `json:"positionEncoding"`
	TextDocumentSync        json.RawMessage `json:"textDocumentSync"`
	DefinitionProvider      json.RawMessage `json:"definitionProvider"`
	ReferencesProvider      json.RawMessage `json:"referencesProvider"`
	ImplementationProvider  json.RawMessage `json:"implementationProvider"`
	CallHierarchyProvider   json.RawMessage `json:"callHierarchyProvider"`
	WorkspaceSymbolProvider json.RawMessage `json:"workspaceSymbolProvider"`
	DiagnosticProvider      json.RawMessage `json:"diagnosticProvider"`
	RenameProvider          json.RawMessage `json:"renameProvider"`
	CodeActionProvider      json.RawMessage `json:"codeActionProvider"`
	FormattingProvider      json.RawMessage `json:"documentFormattingProvider"`
	CompletionProvider      json.RawMessage `json:"completionProvider"`
}

type workspaceFolder struct {
	URI  string `json:"uri"`
	Name string `json:"name"`
}

func (s *session) workspaceFolders() []workspaceFolder {
	return []workspaceFolder{{fileURI(s.workspace), filepath.Base(s.workspace)}}
}

func (s *session) initialize(ctx context.Context) error {
	params := struct {
		ProcessID             int               `json:"processId"`
		RootURI               string            `json:"rootUri"`
		Capabilities          json.RawMessage   `json:"capabilities"`
		InitializationOptions json.RawMessage   `json:"initializationOptions,omitempty"`
		WorkspaceFolders      []workspaceFolder `json:"workspaceFolders"`
		ClientInfo            struct {
			Name string `json:"name"`
		} `json:"clientInfo"`
	}{ProcessID: os.Getpid(), RootURI: fileURI(s.workspace), WorkspaceFolders: s.workspaceFolders(),
		Capabilities: json.RawMessage(`{
			"general":{"positionEncodings":["utf-16"]},
			"window":{"workDoneProgress":true},
			"experimental":{"serverStatusNotification":true},
			"workspace":{"applyEdit":false,"configuration":true,"workspaceEdit":{"documentChanges":true,"resourceOperations":[]},"didChangeWatchedFiles":{"dynamicRegistration":true,"relativePatternSupport":false},"workspaceFolders":true,"symbol":{"dynamicRegistration":false}},
			"textDocument":{
				"synchronization":{"dynamicRegistration":false},
				"definition":{"dynamicRegistration":false,"linkSupport":true},
				"references":{"dynamicRegistration":false},
				"implementation":{"dynamicRegistration":false,"linkSupport":false},
				"callHierarchy":{"dynamicRegistration":false},
				"rename":{"dynamicRegistration":false},
				"codeAction":{"dynamicRegistration":false,"codeActionLiteralSupport":{"codeActionKind":{"valueSet":["","quickfix","refactor","refactor.extract","refactor.inline","refactor.rewrite","source","source.organizeImports","source.fixAll"]}}},
				"formatting":{"dynamicRegistration":false},
				"completion":{"dynamicRegistration":false,"completionItem":{"snippetSupport":false,"insertReplaceSupport":false},"insertTextMode":1},
				"publishDiagnostics":{"versionSupport":true},
				"diagnostic":{"dynamicRegistration":false,"relatedDocumentSupport":false}
			}
		}`)}
	params.ClientInfo.Name = "biv-core"
	params.InitializationOptions = s.record.Request.Initialization
	msg, err := s.call(ctx, "initialize", params)
	if err != nil {
		return fmt.Errorf("initialize: %w", err)
	}
	var result struct {
		Capabilities json.RawMessage `json:"capabilities"`
	}
	if err := json.Unmarshal(msg.Result, &result); err != nil ||
		len(result.Capabilities) == 0 || result.Capabilities[0] != '{' {
		return fmt.Errorf("%w: initialize capabilities must be an object", ErrProtocol)
	}
	var caps capabilities
	if err := json.Unmarshal(result.Capabilities, &caps); err != nil {
		return fmt.Errorf("%w: capabilities: %v", ErrProtocol, err)
	}
	if caps.PositionEncoding == "" {
		caps.PositionEncoding = "utf-16"
	}
	if caps.PositionEncoding != "utf-16" {
		return fmt.Errorf("%w: server selected %s, only utf-16 was offered", ErrUnsupported, caps.PositionEncoding)
	}
	syncKind, openClose, err := synchronization(caps.TextDocumentSync)
	if err != nil {
		return err
	}
	if err := s.notify(ctx, "initialized", struct{}{}); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping || s.record.State != "starting" || s.ctx.Err() != nil {
		return ErrUnavailable
	}
	s.caps, s.syncKind, s.openClose = caps, syncKind, openClose
	s.record.Capabilities = result.Capabilities
	s.record.PositionEncoding, s.record.State = caps.PositionEncoding, "running"
	return nil
}

func synchronization(raw json.RawMessage) (int, bool, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, false, nil
	}
	var options struct {
		OpenClose bool `json:"openClose"`
		Change    int  `json:"change"`
	}
	if raw[0] == '{' {
		if err := json.Unmarshal(raw, &options); err != nil {
			return 0, false, fmt.Errorf("%w: textDocumentSync: %v", ErrProtocol, err)
		}
	} else {
		if err := json.Unmarshal(raw, &options.Change); err != nil {
			return 0, false, fmt.Errorf("%w: textDocumentSync: %v", ErrProtocol, err)
		}
		options.OpenClose = options.Change != 0
	}
	if options.Change < 0 || options.Change > 2 {
		return 0, false, fmt.Errorf("%w: unknown synchronization kind", ErrProtocol)
	}
	return options.Change, options.OpenClose, nil
}

func advertised(raw json.RawMessage) bool {
	return string(raw) == "true" || len(raw) > 0 && raw[0] == '{'
}

func fileURI(path string) string {
	return (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String()
}

func filepathCanonical(path string) (string, error) {
	return filepath.EvalSymlinks(path)
}
