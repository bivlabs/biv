package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestLSPHelperProcess(t *testing.T) {
	if slicesIndex(os.Args, "--lsp-descendant") >= 0 {
		descendantMain()
		os.Exit(0)
	}
	i := slicesIndex(os.Args, "--lsp-helper")
	if i < 0 {
		return
	}
	h := helper{mode: os.Args[i+1], reader: bufio.NewReader(os.Stdin), docs: make(map[string]helperDoc)}
	if os.Args[i+2] != "-" {
		conn, err := net.DialTimeout("tcp", os.Args[i+2], 5*time.Second)
		h.must(err)
		h.must(conn.SetDeadline(time.Now().Add(20 * time.Second)))
		h.control = conn
	}
	h.run()
	os.Exit(0)
}

func slicesIndex(values []string, target string) int {
	for i, value := range values {
		if value == target {
			return i
		}
	}
	return -1
}

type helperDoc struct {
	URI        string `json:"uri"`
	Text       string `json:"text"`
	Version    int    `json:"version"`
	LanguageID string `json:"languageId"`
}

type helper struct {
	mode        string
	reader      *bufio.Reader
	control     net.Conn
	docs        map[string]helperDoc
	watched     []json.RawMessage
	initialized bool
	shutdown    bool
	renamePulls int
}

func (h *helper) must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(23)
	}
}

func (h *helper) require(ok bool, message string) {
	if !ok {
		h.must(fmt.Errorf("fixture protocol: %s", message))
	}
}

func (h *helper) receive() envelope {
	length := -1
	for {
		line, err := h.reader.ReadString('\n')
		h.must(err)
		h.require(strings.HasSuffix(line, "\r\n"), "missing CRLF")
		if line == "\r\n" {
			break
		}
		if strings.HasPrefix(line, "Content-Length: ") {
			length, err = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "Content-Length: ")))
			h.must(err)
		}
	}
	h.require(length > 0 && length <= maxBody, "invalid byte length")
	body := make([]byte, length)
	_, err := io.ReadFull(h.reader, body)
	h.must(err)
	var msg envelope
	h.must(json.Unmarshal(body, &msg))
	h.require(msg.JSONRPC == "2.0", "invalid jsonrpc")
	return msg
}

func (h *helper) send(body string) {
	_, err := fmt.Fprintf(os.Stdout, "Content-Length: %d\r\nContent-Type: application/vscode-jsonrpc; charset=utf-8\r\n\r\n%s", len(body), body)
	h.must(err)
}

func (h *helper) respond(id json.RawMessage, result string) {
	h.send(`{ "jsonrpc":"2.0", "id":` + string(id) + `, "extension":9007199254740993123, "result": ` + result + ` }`)
}

func (h *helper) signal(name string) {
	h.must(json.NewEncoder(h.control).Encode(name))
}

func (h *helper) barrier(name string) {
	h.signal(name)
	var resume string
	h.must(json.NewDecoder(h.control).Decode(&resume))
	h.require(resume == "continue", "barrier acknowledgement")
}

func (h *helper) run() {
	init := h.receive()
	h.require(init.Method == "initialize", "initialize must be first")
	for _, key := range []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN"} {
		h.require(os.Getenv(key) == "", "provider environment was not filtered")
	}
	var params struct {
		Capabilities struct {
			General struct {
				PositionEncodings []string `json:"positionEncodings"`
			} `json:"general"`
			Workspace struct {
				Symbol json.RawMessage `json:"symbol"`
			} `json:"workspace"`
		} `json:"capabilities"`
	}
	h.must(json.Unmarshal(init.Params, &params))
	h.require(len(params.Capabilities.General.PositionEncodings) == 1 &&
		params.Capabilities.General.PositionEncodings[0] == "utf-16", "UTF-16 only")
	if h.mode == "init-hang" {
		h.barrier("initialize")
		for {
			h.receive()
		}
	}
	if h.mode == "init-delay" {
		h.barrier("initialize")
	}
	sync, extra := "1", ""
	if h.mode == "incremental" {
		sync = `{"openClose":true,"change":2}`
	}
	if strings.HasPrefix(h.mode, "pull") {
		extra = `,"diagnosticProvider":{"identifier":"fixture","interFileDependencies":false,"workspaceDiagnostics":false}`
	}
	if h.mode == "utf8" {
		extra = `,"positionEncoding":"utf-8"`
	}
	if h.mode == "names" {
		h.require(len(params.Capabilities.Workspace.Symbol) > 0, "client workspace symbol capability")
		extra = `,"workspaceSymbolProvider":true`
	}
	if strings.HasPrefix(h.mode, "advanced") {
		extra = `,"renameProvider":true,"codeActionProvider":{},"documentFormattingProvider":true,"completionProvider":{}`
	}
	definition := "true"
	if h.mode == "no-capability" {
		definition = "false"
	}
	h.respond(init.ID, `{"capabilities":{"textDocumentSync":`+sync+`,"definitionProvider":`+definition+`,"referencesProvider":{},"native":9007199254740993123`+extra+`}}`)
	for {
		msg := h.receive()
		switch msg.Method {
		case "initialized":
			h.require(!h.initialized, "initialized repeated")
			h.initialized = true
		case "textDocument/didOpen", "textDocument/didChange":
			h.require(h.initialized, "normal notification before initialized")
			h.update(msg)
		case "textDocument/definition", "textDocument/references", "textDocument/diagnostic":
			h.require(h.initialized, "query before initialized")
			h.query(msg)
		case "workspace/symbol":
			h.require(h.initialized, "query before initialized")
			h.symbols(msg)
		case "textDocument/rename", "textDocument/codeAction", "textDocument/formatting", "textDocument/completion":
			h.require(h.initialized, "query before initialized")
			h.advanced(msg)
		case "workspace/didChangeWatchedFiles":
			h.require(h.initialized, "file changes before initialized")
			var params struct {
				Changes []json.RawMessage `json:"changes"`
			}
			h.must(json.Unmarshal(msg.Params, &params))
			h.require(len(params.Changes) > 0, "empty file change notification")
			h.watched = append(h.watched, params.Changes...)
		case "textDocument/didClose":
			var params struct {
				TextDocument textDocumentID `json:"textDocument"`
			}
			h.must(json.Unmarshal(msg.Params, &params))
			_, open := h.docs[params.TextDocument.URI]
			h.require(open, "close of an unopened document")
			delete(h.docs, params.TextDocument.URI)
		case "$/cancelRequest":
			if h.control != nil {
				h.signal("cancelled:" + string(msg.Params))
			}
		case "shutdown":
			h.shutdown = true
			h.respond(msg.ID, "null")
		case "exit":
			h.require(h.shutdown, "exit without shutdown")
			return
		default:
			h.require(false, "unexpected method "+msg.Method)
		}
	}
}

func (h *helper) update(msg envelope) {
	var params struct {
		TextDocument   helperDoc `json:"textDocument"`
		ContentChanges []struct {
			Range *textRange `json:"range"`
			Text  string     `json:"text"`
		} `json:"contentChanges"`
	}
	h.must(json.Unmarshal(msg.Params, &params))
	doc := params.TextDocument
	old := h.docs[doc.URI]
	h.require(doc.Version == old.Version+1, "monotone document version")
	if msg.Method == "textDocument/didChange" {
		h.require(len(params.ContentChanges) == 1, "one change")
		change := params.ContentChanges[0]
		if h.mode == "incremental" {
			h.require(change.Range != nil && change.Range.Start == (position{}) &&
				change.Range.End == (position{2, 0}), "whole old UTF-16 range")
		} else {
			h.require(change.Range == nil, "full sync must omit range")
		}
		doc.Text, doc.LanguageID = change.Text, old.LanguageID
	}
	h.docs[doc.URI] = doc
	switch h.mode {
	case "push", "unversioned", "stale":
		h.push(doc)
	case "names":
		h.pushNames(doc)
	}
}

func helperArgv(mode, address string) []string {
	return []string{os.Args[0], "-test.run=^TestLSPHelperProcess$", "--", "--lsp-helper", mode, address}
}

func boundedTestContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}
