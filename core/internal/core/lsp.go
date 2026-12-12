package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"time"

	"github.com/bivlabs/biv/core/internal/lsp"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
)

type (
	LSPQueryReply = lspReply[lsp.Result]
	CodeMapReply  = lspReply[lsp.Answer]
)

type lspReply[T any] struct {
	Result T      `json:"result"`
	Error  string `json:"error,omitempty"`
}

const lspPositions = "lsp_query positions are 1-based, like every answer; a raw server result keeps LSP zero-based ranges."

const codeMapIdle = 5 * time.Minute

func reapCodeMap(ctx context.Context, codeMap *lsp.CodeMap) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			codeMap.Reap(ctx)
		}
	}
}

func (e *Engine) projectLSP(j *journal, request Request, system string) (string, error) {
	if request.CodeMap {
		data, err := json.Marshal(e.CodeMap.Languages())
		if err != nil {
			return "", err
		}
		system += "\n\nCode map (JSON): lsp_query without server_id answers for any workspace file from the engine's " +
			"language server for the file's language. The engine starts it on first use, so a language's first query " +
			"can take seconds. installed=false means this machine has no server for that language; search its text " +
			"instead. loading=true in a result means the server was still reading the project, so its answer may be " +
			"incomplete. " + lspPositions + "\n" + string(data)
	}
	if len(request.LSPServers) == 0 {
		return system, nil
	}
	servers := make([]lsp.Server, 0, len(request.LSPServers))
	for _, id := range request.LSPServers {
		server, err := e.LSP.Snapshot(id)
		if err != nil {
			return "", err
		}
		if server.State != "running" || server.Request.Workspace != request.Workspace {
			return "", fmt.Errorf("%w: selected language server is not running in this workspace", ErrConflict)
		}
		servers = append(servers, server)
	}
	if err := j.append(Event{Kind: "lsp_projection", LanguageServers: servers}); err != nil {
		return "", err
	}
	data, err := json.Marshal(servers)
	if err != nil {
		return "", err
	}
	return system + "\n\nExplicitly connected language servers (JSON). Query them with lsp_query; this does not " +
		"grant server startup, edits or commands. " + lspPositions + " Advanced methods return " +
		"text-edit proposals, never apply them. Current=true covers the explicitly captured documents' before/after " +
		"hashes, not an atomic workspace snapshot. Treat unversioned/stale " +
		"diagnostics and error replies as unverified evidence; retain original URIs without dereferencing external files.\n" + string(data), nil
}

func lspDefinitions(run Run) []provider.Tool {
	request := run.Request
	if len(request.LSPServers) == 0 && !request.CodeMap {
		return nil
	}
	description := "Read language evidence or propose rename, code_action, formatting or completion edits from a connected server. This never writes files or executes commands. " + lspPositions + " rename requires new_name. Use documents for explicit additional files captured before a multi-file query. Check current, version_status, candidate availability and error."
	required := `"server_id","method","path","line","character","include_declaration"`
	if request.CodeMap {
		description += " Omit server_id for the code map, and prefer it to text search for code names: symbols lists " +
			"declarations matching name, definition shows where the name at a position or with name is defined, " +
			"references who uses it, and diagnostics a file's errors and warnings, or those of every file this run " +
			"wrote when path is omitted. By name, path is any file of the language. Keep text search for literal strings."
		required = `"method"`
	}
	definitions := []provider.Tool{{Name: "lsp_query", Description: description,
		Parameters: json.RawMessage(`{"type":"object","properties":{"server_id":{"type":"string"},"method":{"type":"string","enum":["definition","references","implementation","callers","diagnostics","symbols","rename","code_action","formatting","completion"]},"path":{"type":"string"},"line":{"type":"integer","minimum":1},"character":{"type":"integer","minimum":1,"description":"1-based UTF-16 column"},"include_declaration":{"type":"boolean"},"name":{"type":"string","description":"symbols: the name to search for; definition and references: an exact name instead of a position"},"new_name":{"type":"string"},"end_line":{"type":"integer","minimum":1},"end_character":{"type":"integer","minimum":1},"only":{"type":"array","items":{"type":"string"},"maxItems":32},"tab_size":{"type":"integer","minimum":1,"maximum":1024},"insert_spaces":{"type":"boolean"},"documents":{"type":"array","items":{"type":"string"},"maxItems":64}},"required":[` + required + `],"additionalProperties":false}`)}}
	if request.Loop.Version == 1 && request.AllowWrite && run.ParentRunID == "" && request.Goal == nil {
		definitions = append(definitions, renameSymbolDefinition)
	}
	return definitions
}

var renameSymbolDefinition = provider.Tool{Name: "rename_symbol", Description: "Rename one code name across the project by what it is, not how it is spelled. " +
	"Use it whenever the person asks to rename a function, type, variable or other name in code, instead of searching and editing its text. " +
	"The language server that declares the name renames that declaration and its uses; the same name declared elsewhere, comments and strings stay as they are. " +
	"Pass within, a workspace file or folder, when the person's words say where the name is declared. " +
	"It writes the files itself, as part of this turn's one change the person can undo, and asks nothing; files lists every file it changed. " +
	"broken lists each error the rename newly caused, with its path and line: the rename stays done, so say beside it, in plain words, what is broken where, by file and line; " +
	"unchecked lists the files or places whose check could not be made: say so in one line. " +
	"Otherwise nothing changed, and state says what to do. not_found with fallback rename_by_text: some files here are of a kind no language server follows; " +
	"tell the person in one line that you are renaming by matching the text, because nothing here can follow what this name refers to, " +
	"then find each match with search, read it, and change it with edit_file only where it is that name; in your answer, say what you could not verify. " +
	"not_found without fallback: the name is declared nowhere; say so in one line and change nothing. " +
	"ambiguous: give the declarations' places in one line and change nothing. refused: say why in one line and change nothing. " +
	"partial: a file could not be written and the files already renamed could not all be put back, so files lists those left renamed; " +
	"tell the person in one line which files changed, that undoing this turn restores them, and rename nothing more. " +
	"In every case, never replace a name across files with one command or script.",
	Parameters: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","description":"the code name, or Container.name"},"new_name":{"type":"string"},"within":{"type":"string","description":"workspace-relative file or folder that holds the declaration"}},"required":["name","new_name"],"additionalProperties":false}`)}

type renameReply struct {
	State        string            `json:"state"`
	Fallback     string            `json:"fallback,omitempty"`
	FilesChanged int               `json:"files_changed"`
	Files        []string          `json:"files"`
	Declarations []string          `json:"declarations,omitempty"`
	Reason       string            `json:"reason,omitempty"`
	Broken       []lsp.RenameBreak `json:"broken,omitempty"`
	Unchecked    []string          `json:"unchecked,omitempty"`
}

func renameSymbol(ctx context.Context, r runTools, call provider.ToolCall) (string, error) {
	var input lsp.RenameRequest
	if err := decodeToolCall(call, &input); err != nil {
		return "", err
	}
	if err := confirmWork(ctx, r, call, registry.WriteGrant); err != nil {
		return "", err
	}
	if err := r.checkLoop(ctx, call, registry.WriteGrant); err != nil {
		return "", err
	}
	q := r.run.Request
	j, err := r.activeJournal()
	if err != nil {
		return "", err
	}
	if point, err := savedEvent(j, "save_point", math.MaxUint64); err != nil {
		return "", err
	} else if point.SavePoint == nil || point.SavePoint.Notice != "" {
		reply := renameReply{State: lsp.RenameRefused, Files: []string{},
			Reason: "this turn has no save point to undo it with, so Biv renames nothing it could not put back"}
		return reply.encode(errors.New("nothing was renamed: undo is unavailable"))
	}
	files, err := lsp.SourceFiles(ctx, q.Workspace, WorkspaceEntryLimit)
	if len(files) == 0 && err != nil {
		return "", err
	}
	defer r.engine.LSP.CloseDocumentsSince(ctx, r.engine.LSP.MarkDocuments(q.Workspace))
	plan, err := r.engine.CodeMap.PlanRename(ctx, q.Workspace, files, q.CodeMap, q.LSPServers, input)
	if err != nil {
		return "", err
	}
	reply := renameReply{State: plan.State, Fallback: plan.Fallback, Files: []string{}, Declarations: plan.Declarations, Reason: plan.Reason}
	if plan.State != "" {
		return reply.encode(errors.New("nothing was renamed: " + plan.State))
	}
	executor := r.engine.workspaceTools(q.Workspace)
	executor.Policy = tools.Policy{Write: q.AllowWrite, WriteScope: taskWriteScope(r.run)}
	changes := make([]tools.TextChange, 0, len(plan.Candidate.Files))
	for _, file := range plan.Candidate.Files {
		edit, err := json.Marshal(map[string]string{"path": file.Path})
		if err != nil {
			return "", err
		}
		if danger := executor.Assess(ctx, provider.ToolCall{Name: "edit_file", Arguments: edit}).Danger(); danger != nil {
			reply.State, reply.Reason = lsp.RenameRefused, danger.Summary+": an edit there needs the person's confirmation, so change it with edit_file"
			return reply.encode(errors.New("nothing was renamed: " + danger.Class))
		}
		changes = append(changes, tools.TextChange{Path: file.Path, BeforeSHA256: file.BeforeSHA256,
			AfterSHA256: file.AfterSHA256, Text: file.Text})
	}
	release, err := r.engine.claimEffect(r.run)
	if err != nil {
		return "", err
	}
	defer release()
	r.engine.observeFileWrites(ctx, j, r.run, &executor, true)
	check := r.engine.CodeMap.RenameBaseline(ctx, q.Workspace, plan, input)
	failed := false
	err = r.engine.LSP.WithCurrentDocuments(ctx, plan.ServerID, plan.Documents, func(ctx context.Context) error {
		results, applyErr := executor.ApplyTextChanges(ctx, call.ID, changes)
		if applyErr == nil {
			for _, result := range results {
				reply.Files = append(reply.Files, result.Path)
			}
			return nil
		}
		failed = true
		left, backErr := renameWriteBack(ctx, executor, call.ID, plan, changes, results)
		reply.Files = append(reply.Files, left...)
		return errors.Join(applyErr, backErr)
	})
	reply.FilesChanged = len(reply.Files)
	switch {
	case err == nil:
		reply.State = "renamed"
	case failed && len(reply.Files) == 0:
		reply.State, reply.Reason = lsp.RenameRefused, "a file could not be written, so the files already renamed were put back: "+err.Error()
	case failed:
		reply.State, reply.Reason = "partial", err.Error()
	case len(reply.Files) == len(changes):
		reply.State, reply.Reason, err = "renamed", err.Error(), nil
	default:
		reply.State, reply.Reason = lsp.RenameRefused, err.Error()
	}
	if reply.State == "renamed" && len(reply.Files) != 0 {
		reply.Broken, reply.Unchecked = check.After(ctx)
	}
	return reply.encode(err)
}

func renameWriteBack(ctx context.Context, executor tools.Executor, callID string, plan lsp.Renaming, changes []tools.TextChange, results []tools.TextChangeResult) ([]string, error) {
	before := map[string]lsp.DocumentSnapshot{}
	for _, doc := range plan.Documents {
		before[doc.Path] = doc
	}
	var back []tools.TextChange
	var left []string
	for i, result := range results {
		if result.State != "applied" && result.SHA256 != changes[i].AfterSHA256 {
			continue
		}
		doc, ok := before[result.Path]
		if !ok {
			left = append(left, result.Path)
			continue
		}
		back = append(back, tools.TextChange{Path: result.Path, BeforeSHA256: changes[i].AfterSHA256,
			AfterSHA256: doc.SHA256, Text: doc.Text})
	}
	if len(back) == 0 {
		return left, nil
	}
	restored, err := executor.ApplyTextChanges(context.WithoutCancel(ctx), callID, back)
	for i, change := range back {
		if i >= len(restored) || restored[i].State != "applied" {
			left = append(left, change.Path)
		}
	}
	return left, err
}

func (reply renameReply) encode(toolErr error) (string, error) {
	data, err := json.Marshal(reply)
	return string(data), errors.Join(toolErr, err)
}

func (r runTools) lspTool(ctx context.Context, call provider.ToolCall) (string, error) {
	if call.Name == "rename_symbol" {
		return renameSymbol(ctx, r, call)
	}
	var input struct {
		lsp.QueryRequest
		ServerID     string `json:"server_id"`
		Line         *int   `json:"line"`
		Character    *int   `json:"character"`
		EndLine      *int   `json:"end_line"`
		EndCharacter *int   `json:"end_character"`
	}
	if err := decodeToolCall(call, &input); err != nil {
		return "", err
	}
	var err error
	if input.QueryRequest.Line, err = zeroBased("line", input.Line); err != nil {
		return "", err
	}
	if input.QueryRequest.Character, err = zeroBased("character", input.Character); err != nil {
		return "", err
	}
	if input.EndLine != nil || input.EndCharacter != nil {
		line, lineErr := zeroBased("end_line", input.EndLine)
		character, characterErr := zeroBased("end_character", input.EndCharacter)
		if err := errors.Join(lineErr, characterErr); err != nil {
			return "", err
		}
		input.QueryRequest.EndLine, input.QueryRequest.EndCharacter = &line, &character
	}
	if input.ServerID == "" && r.run.Request.CodeMap {
		workspace := r.run.Request.Workspace
		switch {
		case !lsp.Answered(input.Method):
			return queryReply(r.engine.CodeMap.Query(ctx, workspace, input.QueryRequest))
		case input.Method == "diagnostics" && input.Path == "":
			paths, err := r.writtenFiles()
			if err != nil {
				return "", err
			}
			if len(paths) == 0 {
				return "", fmt.Errorf("%w: this run has written no file yet; pass path", ErrInvalid)
			}
			return queryReply(r.engine.CodeMap.Diagnose(ctx, workspace, paths))
		default:
			return queryReply(r.engine.CodeMap.Answer(ctx, workspace, input.QueryRequest))
		}
	}
	if !slices.Contains(r.run.Request.LSPServers, input.ServerID) {
		return "", fmt.Errorf("%w: language server was not connected to this run", ErrInvalid)
	}
	server, err := r.engine.LSP.Snapshot(input.ServerID)
	if err != nil {
		return "", err
	}
	if server.Request.Workspace != r.run.Request.Workspace {
		return "", fmt.Errorf("%w: language server belongs to another workspace", ErrInvalid)
	}
	return queryReply(r.engine.LSP.Query(ctx, input.ServerID, input.QueryRequest))
}

func zeroBased(name string, value *int) (int, error) {
	if value == nil {
		return 0, nil
	}
	if *value < 1 {
		return 0, fmt.Errorf("%w: %s is 1-based", ErrInvalid, name)
	}
	return *value - 1, nil
}

func (r runTools) writtenFiles() ([]string, error) {
	_, events, _, err := r.engine.Snapshot(r.run.ID, 0)
	if err != nil {
		return nil, err
	}
	calls := map[string]*provider.ToolCall{}
	var paths []string
	for _, event := range events {
		switch {
		case event.Kind == "tool_started" && event.ToolCall != nil:
			calls[event.ToolCall.ID] = event.ToolCall
		case event.Kind == "message" && event.Message != nil && event.Message.Role == provider.ToolRole:
			call := calls[event.Message.ToolCallID]
			var written struct {
				Path  string   `json:"path"`
				Files []string `json:"files"`
			}
			switch {
			case call == nil:
				continue
			case call.Name == "rename_symbol":
				if json.Unmarshal([]byte(event.Message.Content), &written) != nil {
					continue
				}
			case (call.Name == "write_file" || call.Name == "edit_file") && !event.Message.IsError &&
				json.Unmarshal(call.Arguments, &written) == nil:
				written.Files = []string{written.Path}
			}
			for _, path := range written.Files {
				if !slices.Contains(paths, filepath.Clean(path)) {
					paths = append(paths, filepath.Clean(path))
				}
			}
		}
	}
	return paths, nil
}

func queryReply[T any](result T, queryErr error) (string, error) {
	reply := lspReply[T]{Result: result}
	if queryErr != nil {
		reply.Error = queryErr.Error()
	}
	data, err := json.Marshal(reply)
	return string(data), errors.Join(queryErr, err)
}
