package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

func (m *Manager) Query(ctx context.Context, id string, request QueryRequest) (Result, error) {
	if err := request.Validate(); err != nil {
		return Result{}, err
	}
	request.Only, request.Documents = slices.Clone(request.Only), slices.Clone(request.Documents)
	if request.EndLine != nil {
		line, character := *request.EndLine, *request.EndCharacter
		request.EndLine, request.EndCharacter = &line, &character
	}
	if request.InsertSpaces != nil {
		spaces := *request.InsertSpaces
		request.InsertSpaces = &spaces
	}
	ctx, cancel := context.WithTimeout(ctx, queryMax)
	defer cancel()
	s, err := m.find(id)
	if err != nil {
		return Result{}, err
	}
	stop := context.AfterFunc(s.queryCtx, cancel)
	defer stop()
	select {
	case s.queryGate <- struct{}{}:
		defer func() { <-s.queryGate }()
	case <-ctx.Done():
		return Result{}, ctx.Err()
	}
	s.mu.Lock()
	running := s.record.State == "running" && !s.stopping
	caps := s.caps
	s.mu.Unlock()
	if !running {
		return Result{}, ErrUnavailable
	}
	switch request.Method {
	case "definition":
		if !advertised(caps.DefinitionProvider) {
			return Result{}, ErrUnsupported
		}
	case "references":
		if !advertised(caps.ReferencesProvider) {
			return Result{}, ErrUnsupported
		}
	case "implementation":
		if !advertised(caps.ImplementationProvider) {
			return Result{}, ErrUnsupported
		}
	case "callers":
		if !advertised(caps.CallHierarchyProvider) {
			return Result{}, ErrUnsupported
		}
	case "diagnostics":
	case "symbols":
		if !advertised(caps.WorkspaceSymbolProvider) {
			return Result{}, ErrUnsupported
		}
	case "rename":
		if !advertised(caps.RenameProvider) {
			return Result{}, ErrUnsupported
		}
	case "code_action":
		if !advertised(caps.CodeActionProvider) {
			return Result{}, ErrUnsupported
		}
	case "formatting":
		if !advertised(caps.FormattingProvider) {
			return Result{}, ErrUnsupported
		}
	case "completion":
		if !advertised(caps.CompletionProvider) {
			return Result{}, ErrUnsupported
		}
	default:
		return Result{}, ErrUnsupported
	}
	if err := s.syncWorkspace(ctx); err != nil {
		return Result{}, err
	}
	settled := s.waitSettled(ctx, settleMax)
	data, err := s.readDocument(ctx, request.Path)
	if err != nil {
		return Result{}, err
	}
	if _, err := positionOffset(string(data), position{request.Line, request.Character}); err != nil {
		return Result{}, err
	}
	if request.EndLine != nil {
		if _, err := positionOffset(string(data), position{*request.EndLine, *request.EndCharacter}); err != nil {
			return Result{}, err
		}
	}
	d, err := s.syncDocument(ctx, request.Path, data)
	if err != nil {
		return Result{}, err
	}
	s.useDocument(d)
	result := Result{ServerID: id, Method: request.Method, Path: request.Path, URI: d.uri,
		DocumentVersion: d.version, DocumentSHA256: d.hash, PositionEncoding: "utf-16",
		Source: "response", VersionStatus: "matched", Loading: !settled}
	var captured []*document
	if advancedMethod(request.Method) {
		result.Query = &request
		paths := append([]string{request.Path}, request.Documents...)
		seen, size := map[string]bool{}, 0
		for _, path := range paths {
			if seen[path] {
				continue
			}
			if len(captured) == maxDocuments {
				return Result{}, fmt.Errorf("%w: at most 64 query documents", ErrLimit)
			}
			content := data
			if path != request.Path {
				content, err = s.readDocument(ctx, path)
				if err != nil {
					return Result{}, err
				}
			}
			size += len(content)
			if size > maxBody {
				return Result{}, fmt.Errorf("%w: query document text exceeds 4 MiB", ErrLimit)
			}
			doc := d
			if path != request.Path {
				doc, err = s.syncDocument(ctx, path, content)
				if err != nil {
					return Result{}, err
				}
				s.useDocument(doc)
			}
			seen[path] = true
			captured = append(captured, doc)
			result.Documents = append(result.Documents, DocumentSnapshot{
				Path: path, URI: doc.uri, Version: doc.version, SHA256: doc.hash, Text: string(content)})
		}
	}
	var msg wireMessage
	ask := func() {
		if request.Method == "diagnostics" {
			msg, result.Source, result.VersionStatus, err = s.diagnostics(ctx, d)
			return
		}
		if request.Method == "callers" {
			msg, err = s.callers(ctx, d, request)
			return
		}
		if request.Method == "symbols" {
			msg, err = s.call(ctx, "workspace/symbol", struct {
				Query string `json:"query"`
			}{request.Name})
			return
		}
		if advancedMethod(request.Method) {
			msg, err = s.advancedQuery(ctx, d, request)
			return
		}
		params := struct {
			TextDocument textDocumentID `json:"textDocument"`
			Position     position       `json:"position"`
			Context      *struct {
				IncludeDeclaration bool `json:"includeDeclaration"`
			} `json:"context,omitempty"`
		}{TextDocument: textDocumentID{d.uri}, Position: position{request.Line, request.Character}}
		if request.Method == "references" {
			params.Context = &struct {
				IncludeDeclaration bool `json:"includeDeclaration"`
			}{request.IncludeDeclaration}
		}
		msg, err = s.call(ctx, "textDocument/"+request.Method, params)
	}
	ask()
	if rpcErr := (*RPCError)(nil); errors.As(err, &rpcErr) && rpcErr.Code == -32801 && ctx.Err() == nil {
		result.Loading = !s.waitSettled(ctx, settleMax)
		ask()
	}
	result.Message, result.Payload = slices.Clone(msg.raw), slices.Clone(msg.Result)
	if result.Source == "push" {
		result.Payload = slices.Clone(msg.Params)
	}
	after, afterErr := s.readDocument(context.WithoutCancel(ctx), request.Path)
	if afterErr == nil {
		result.AfterSHA256 = digest(after)
	}
	s.mu.Lock()
	stable := d.version == result.DocumentVersion && d.hash == result.DocumentSHA256
	healthy := s.record.State == "running" && !s.stopping
	s.mu.Unlock()
	stable = stable && afterErr == nil && result.AfterSHA256 == result.DocumentSHA256
	for index, doc := range captured {
		snapshot := &result.Documents[index]
		content, readErr := s.readDocument(context.WithoutCancel(ctx), snapshot.Path)
		if readErr == nil {
			snapshot.AfterSHA256 = digest(content)
		}
		s.mu.Lock()
		snapshot.Current = doc.version == snapshot.Version && doc.hash == snapshot.SHA256 &&
			readErr == nil && snapshot.AfterSHA256 == snapshot.SHA256 && healthy && err == nil && ctx.Err() == nil
		s.mu.Unlock()
		stable = stable && snapshot.Current
		afterErr = errors.Join(afterErr, readErr)
	}
	s.mu.Lock()
	healthy = s.record.State == "running" && !s.stopping
	s.mu.Unlock()
	if !healthy {
		for index := range result.Documents {
			result.Documents[index].Current = false
		}
	}
	if !stable && result.VersionStatus == "matched" {
		result.VersionStatus = "stale"
	}
	result.Current = stable && healthy && err == nil && ctx.Err() == nil &&
		result.VersionStatus == "matched" && len(result.Message) > 0
	if result.Query != nil && err == nil && ctx.Err() == nil {
		candidates, proposalErr := editCandidates(result, s.record.Request.Workspace)
		result.Candidates = candidates
		if proposalErr != nil {
			result.Current = false
			err = proposalErr
		}
	}
	return result, errors.Join(err, afterErr, ctx.Err())
}

func (s *session) advancedQuery(ctx context.Context, d *document, query QueryRequest) (wireMessage, error) {
	switch query.Method {
	case "rename":
		return s.call(ctx, "textDocument/rename", struct {
			TextDocument textDocumentID `json:"textDocument"`
			Position     position       `json:"position"`
			NewName      string         `json:"newName"`
		}{textDocumentID{d.uri}, position{query.Line, query.Character}, query.NewName})
	case "code_action":
		end := position{query.Line, query.Character}
		if query.EndLine != nil {
			end = position{*query.EndLine, *query.EndCharacter}
		}
		params := struct {
			TextDocument textDocumentID `json:"textDocument"`
			Range        textRange      `json:"range"`
			Context      struct {
				Diagnostics []json.RawMessage `json:"diagnostics"`
				Only        []string          `json:"only,omitempty"`
			} `json:"context"`
		}{TextDocument: textDocumentID{d.uri}, Range: textRange{position{query.Line, query.Character}, end}}
		params.Context.Diagnostics, params.Context.Only = []json.RawMessage{}, query.Only
		return s.call(ctx, "textDocument/codeAction", params)
	case "formatting":
		tabSize, spaces := query.TabSize, true
		if tabSize == 0 {
			tabSize = 4
		}
		if query.InsertSpaces != nil {
			spaces = *query.InsertSpaces
		}
		return s.call(ctx, "textDocument/formatting", struct {
			TextDocument textDocumentID `json:"textDocument"`
			Options      struct {
				TabSize      int  `json:"tabSize"`
				InsertSpaces bool `json:"insertSpaces"`
			} `json:"options"`
		}{textDocumentID{d.uri}, struct {
			TabSize      int  `json:"tabSize"`
			InsertSpaces bool `json:"insertSpaces"`
		}{tabSize, spaces}})
	default:
		return s.call(ctx, "textDocument/completion", struct {
			TextDocument textDocumentID `json:"textDocument"`
			Position     position       `json:"position"`
		}{textDocumentID{d.uri}, position{query.Line, query.Character}})
	}
}

func (s *session) diagnostics(ctx context.Context, d *document) (wireMessage, string, string, error) {
	if advertised(s.caps.DiagnosticProvider) {
		var options struct {
			Identifier string `json:"identifier"`
		}
		if len(s.caps.DiagnosticProvider) > 0 && s.caps.DiagnosticProvider[0] == '{' {
			if err := json.Unmarshal(s.caps.DiagnosticProvider, &options); err != nil {
				return wireMessage{}, "pull", "unversioned", fmt.Errorf("%w: diagnostic options", ErrProtocol)
			}
		}
		msg, err := s.call(ctx, "textDocument/diagnostic", struct {
			TextDocument textDocumentID `json:"textDocument"`
			Identifier   string         `json:"identifier,omitempty"`
		}{textDocumentID{d.uri}, options.Identifier})
		if err != nil {
			return msg, "pull", "matched", err
		}
		var report struct {
			Kind  string          `json:"kind"`
			Items json.RawMessage `json:"items"`
		}
		if err := json.Unmarshal(msg.Result, &report); err != nil || report.Kind != "full" ||
			len(report.Items) == 0 || report.Items[0] != '[' {
			return msg, "pull", "matched", fmt.Errorf("%w: expected full diagnostic report with items", ErrProtocol)
		}
		return msg, "pull", "matched", nil
	}
	for {
		s.mu.Lock()
		diagnostic, changed := d.diag, d.changed
		s.mu.Unlock()
		if diagnostic != nil {
			switch {
			case diagnostic.version == nil:
				return diagnostic.msg, "push", "unversioned", nil
			case *diagnostic.version == d.version:
				return diagnostic.msg, "push", "matched", nil
			}
		}
		select {
		case <-changed:
		case <-ctx.Done():
			s.mu.Lock()
			diagnostic = d.diag
			s.mu.Unlock()
			if diagnostic != nil {
				status := "stale"
				switch {
				case diagnostic.version == nil:
					status = "unversioned"
				case *diagnostic.version == d.version:
					status = "matched"
				}
				return diagnostic.msg, "push", status, ctx.Err()
			}
			return wireMessage{}, "push", "unversioned", ctx.Err()
		case <-s.ctx.Done():
			return wireMessage{}, "push", "unversioned", ErrUnavailable
		}
	}
}

func (s *session) callers(ctx context.Context, d *document, request QueryRequest) (wireMessage, error) {
	params := struct {
		TextDocument textDocumentID `json:"textDocument"`
		Position     position       `json:"position"`
	}{TextDocument: textDocumentID{d.uri}, Position: position{request.Line, request.Character}}
	prepared, err := s.call(ctx, "textDocument/prepareCallHierarchy", params)
	if err != nil {
		return prepared, err
	}
	var items []json.RawMessage
	if err := json.Unmarshal(prepared.Result, &items); err != nil || len(items) == 0 {
		return prepared, nil
	}
	return s.call(ctx, "callHierarchy/incomingCalls", struct {
		Item json.RawMessage `json:"item"`
	}{items[0]})
}
