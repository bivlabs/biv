package core_test

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestLSPEditHelperProcess(t *testing.T) {
	if len(os.Args) < 2 || os.Args[len(os.Args)-1] != "--lsp-edit-helper" {
		return
	}
	reader := bufio.NewReader(os.Stdin)
	type document struct {
		URI     string `json:"uri"`
		Version int    `json:"version"`
		Text    string `json:"text"`
	}
	docs := map[string]document{}
	send := func(body []byte) {
		if _, err := fmt.Fprintf(os.Stdout, "Content-Length: %d\r\n\r\n%s", len(body), body); err != nil {
			t.Fatal(err)
		}
	}
	for {
		length := -1
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			if line == "\r\n" {
				break
			}
			if strings.HasPrefix(line, "Content-Length: ") {
				length, err = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "Content-Length: ")))
				if err != nil {
					t.Fatal(err)
				}
			}
		}
		if length <= 0 || length > 4<<20 {
			t.Fatal("invalid fixture frame")
		}
		body := make([]byte, length)
		if _, err := io.ReadFull(reader, body); err != nil {
			t.Fatal(err)
		}
		var message struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(body, &message); err != nil {
			t.Fatal(err)
		}
		result := json.RawMessage("null")
		switch message.Method {
		case "initialize":
			result = json.RawMessage(`{"capabilities":{"textDocumentSync":1,"renameProvider":true,"workspaceSymbolProvider":true,"definitionProvider":true,"codeActionProvider":true}}`)
		case "initialized", "$/cancelRequest", "textDocument/didClose", "workspace/didChangeWatchedFiles":
			continue
		case "exit":
			os.Exit(0)
		case "shutdown":
		case "textDocument/didOpen", "textDocument/didChange":
			var params struct {
				TextDocument document `json:"textDocument"`
				Changes      []struct {
					Text string `json:"text"`
				} `json:"contentChanges"`
			}
			if err := json.Unmarshal(message.Params, &params); err != nil {
				t.Fatal(err)
			}
			doc := params.TextDocument
			if message.Method == "textDocument/didChange" {
				if len(params.Changes) != 1 {
					t.Fatal("one full document change required")
				}
				doc.Text = params.Changes[0].Text
			}
			docs[doc.URI] = doc
			diagnostics := "[]"
			if strings.Contains(doc.Text, "broken") {
				diagnostics = `[{"range":{"start":{"line":1,"character":13},"end":{"line":1,"character":14}},"severity":1,"message":"undefined: x"}]`
			}
			uri, _ := json.Marshal(doc.URI)
			send([]byte(fmt.Sprintf(`{"jsonrpc":"2.0","method":"textDocument/publishDiagnostics","params":{"uri":%s,"version":%d,"diagnostics":%s}}`, uri, doc.Version, diagnostics)))
			continue
		case "textDocument/definition", "textDocument/codeAction":
			var params struct {
				TextDocument document                                           `json:"textDocument"`
				Position     struct{ Line, Character int }                      `json:"position"`
				Range        struct{ Start, End struct{ Line, Character int } } `json:"range"`
			}
			if err := json.Unmarshal(message.Params, &params); err != nil {
				t.Fatal(err)
			}
			if message.Method == "textDocument/codeAction" {
				if params.Range.Start.Line != 1 || params.Range.Start.Character != 4 || params.Range.End.Line != 1 || params.Range.End.Character != 10 {
					t.Fatal("code action range was not converted to zero-based", string(message.Params))
				}
				result = json.RawMessage("[]")
				break
			}
			if params.Position.Line != 1 || params.Position.Character != 4 {
				t.Fatal("definition position was not converted to zero-based", string(message.Params))
			}
			uri, _ := json.Marshal(params.TextDocument.URI)
			result = json.RawMessage(fmt.Sprintf(`[{"uri":%s,"range":{"start":{"line":1,"character":4},"end":{"line":1,"character":10}}}]`, uri))
		case "workspace/symbol":
			var params struct {
				Query string `json:"query"`
			}
			if err := json.Unmarshal(message.Params, &params); err != nil || params.Query != "broken" {
				t.Fatal("unexpected workspace symbol query", string(message.Params))
			}
			for uri := range docs {
				encoded, _ := json.Marshal(uri)
				result = json.RawMessage(fmt.Sprintf(`[{"name":"broken","kind":13,"location":{"uri":%s,"range":{"start":{"line":1,"character":4},"end":{"line":1,"character":10}}}}]`, encoded))
			}
		case "textDocument/rename":
			var params struct {
				TextDocument document `json:"textDocument"`
				NewName      string   `json:"newName"`
			}
			if err := json.Unmarshal(message.Params, &params); err != nil {
				t.Fatal(err)
			}
			doc, ok := docs[params.TextDocument.URI]
			if !ok || doc.Text != "package sample\nvar old = 1\nvar use = old\n" {
				t.Fatal("rename source was not the exact synchronized text")
			}
			uri, _ := json.Marshal(doc.URI)
			name, _ := json.Marshal(params.NewName)
			result = json.RawMessage(fmt.Sprintf(`{"documentChanges":[{"textDocument":{"uri":%s,"version":%d},"edits":[{"range":{"start":{"line":1,"character":4},"end":{"line":1,"character":7}},"newText":%s},{"range":{"start":{"line":2,"character":10},"end":{"line":2,"character":13}},"newText":%s}]}],"native":9007199254740993123}`, uri, doc.Version, name, name))
		default:
			t.Fatal("unexpected fixture method", message.Method)
		}
		send([]byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s,"native":9007199254740993123}`, message.ID, result)))
	}
}
