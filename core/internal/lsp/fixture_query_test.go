package lsp

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

const nativeLocation = `{ "uri":"file:///outside/not-read.go", "range":{"start":{"line":0,"character":0},"end":{"line":0,"character":1}}, "native":9007199254740993123 }`

func (h *helper) query(msg envelope) {
	var params struct {
		TextDocument textDocumentID `json:"textDocument"`
		Position     position       `json:"position"`
		Context      *struct {
			IncludeDeclaration bool `json:"includeDeclaration"`
		} `json:"context"`
		Identifier       string          `json:"identifier"`
		PreviousResultID json.RawMessage `json:"previousResultId"`
	}
	h.must(json.Unmarshal(msg.Params, &params))
	doc, ok := h.docs[params.TextDocument.URI]
	h.require(ok, "query document must be open")
	if h.mode == "watch" {
		texts, languages := make(map[string]string, len(h.docs)), make(map[string]string, len(h.docs))
		for uri, open := range h.docs {
			texts[uri], languages[uri] = open.Text, open.LanguageID
		}
		encoded, err := json.Marshal(struct {
			Watched   []json.RawMessage `json:"watched"`
			Docs      map[string]string `json:"docs"`
			Languages map[string]string `json:"languages"`
		}{h.watched, texts, languages})
		h.must(err)
		h.watched = nil
		h.respond(msg.ID, string(encoded))
		return
	}
	if h.mode == "names" {
		h.locations(msg, doc.URI)
		return
	}
	if msg.Method == "textDocument/diagnostic" {
		h.require(params.Identifier == "fixture" && params.PreviousResultID == nil, "full pull without previous result ID")
		if h.mode == "pull-silent" || h.mode == "pull-late" && h.renamePulls > 0 {
			h.signal("diagnostic")
			return
		}
		h.renamePulls++
		if h.mode == "pull-unchanged" {
			h.respond(msg.ID, `{"kind":"unchanged","resultId":"not-requested"}`)
		} else {
			h.respond(msg.ID, `{ "kind":"full", "items":[], "native":9007199254740993123 }`)
		}
		return
	}
	if msg.Method == "textDocument/references" {
		h.require(params.Context != nil && params.Context.IncludeDeclaration, "include declaration")
		h.respond(msg.ID, "["+nativeLocation+"]")
		return
	}
	h.require(params.Position == (position{0, 3}), "UTF-16 position must survive transport")
	switch h.mode {
	case "cancel":
		h.barrier("request:" + string(msg.ID))
		cancel := h.receive()
		h.require(cancel.Method == "$/cancelRequest", "request cancellation")
		var params struct {
			ID json.RawMessage `json:"id"`
		}
		h.must(json.Unmarshal(cancel.Params, &params))
		h.require(string(params.ID) == string(msg.ID), "cancellation ID must match")
		h.signal("cancelled")
		return
	case "drift":
		h.barrier("request")
	case "die":
		fmt.Fprint(os.Stderr, strings.Repeat("stderr", 10000))
		os.Exit(17)
	case "bad-frame":
		h.send(`{"jsonrpc":"2.0"}`)
		return
	case "readonly":
		h.readonlyRequests()
	case "long-stream":
		for range 6 {
			h.send(`{"jsonrpc":"2.0","method":"window/logMessage","params":{"type":4,"message":"` +
				strings.Repeat("x", 256<<10) + `"}}`)
		}
	case "descendant":
		h.descendant()
	case "null":
		h.respond(msg.ID, "null")
		return
	case "array":
		h.respond(msg.ID, "["+nativeLocation+"]")
		return
	case "links":
		h.respond(msg.ID, `[{"targetUri":"file:///outside/target.go","targetRange":{"start":{"line":0,"character":0},"end":{"line":0,"character":1}},"targetSelectionRange":{"start":{"line":0,"character":0},"end":{"line":0,"character":1}},"native":9007199254740993123}]`)
		return
	case "echo-text":
		encoded, err := json.Marshal(doc)
		h.must(err)
		h.respond(msg.ID, string(encoded))
		return
	}
	h.respond(msg.ID, nativeLocation)
}

func (h *helper) push(doc helperDoc) {
	uri, err := json.Marshal(doc.URI)
	h.must(err)
	h.send(fmt.Sprintf(`{"jsonrpc":"2.0","method":"textDocument/publishDiagnostics","params":{"uri":"file:///unrelated.go","version":%d,"diagnostics":[{"message":"wrong URI"}]}}`, doc.Version))
	h.send(fmt.Sprintf(`{"jsonrpc":"2.0","method":"textDocument/publishDiagnostics","params":{"uri":%s,"version":%d,"diagnostics":[{"message":"old version"}]}}`, uri, doc.Version-1))
	if h.mode == "stale" {
		h.send(`{"jsonrpc":"2.0","id":"barrier","method":"window/showMessageRequest","params":{"type":3,"message":"barrier"}}`)
		reply := h.receive()
		h.require(string(reply.Result) == "null", "reader barrier")
		h.signal("published")
		return
	}
	version := fmt.Sprintf(`,"version":%d`, doc.Version)
	if h.mode == "unversioned" {
		version = ""
	}
	h.send(`{ "jsonrpc":"2.0", "method":"textDocument/publishDiagnostics", "native":9007199254740993123, "params": { "uri":` + string(uri) + version + `, "diagnostics":[], "native":9007199254740993123 } }`)
}

func (h *helper) readonlyRequests() {
	cases := []struct {
		method string
		params string
		result string
		code   int
	}{
		{"workspace/applyEdit", `{"edit":{"changes":{"file:///should-not-write":[{"newText":"WRITTEN"}]}}}`, "", 0},
		{"workspace/executeCommand", `{"command":"touch","arguments":["should-not-write"]}`, "", -32601},
		{"client/registerCapability", `{"registrations":[{"id":"write","method":"workspace/executeCommand"}]}`, "", -32601},
		{"workspace/configuration", `{"items":[{"section":"a"},{"section":"b"}]}`, "[null,null]", 0},
		{"workspace/configuration", `{}`, "", -32602},
		{"unknown/request", `{}`, "", -32601},
	}
	for _, tc := range cases {
		h.send(`{"jsonrpc":"2.0","id":9007199254740993123,"method":"` + tc.method + `","params":` + tc.params + `}`)
		reply := h.receive()
		h.require(string(reply.ID) == "9007199254740993123", "exact native request ID")
		if tc.code != 0 {
			h.require(reply.Error != nil && reply.Error.Code == tc.code, "explicit protocol error")
		} else if tc.method == "workspace/applyEdit" {
			var result struct {
				Applied *bool `json:"applied"`
			}
			h.must(json.Unmarshal(reply.Result, &result))
			h.require(result.Applied != nil && !*result.Applied, "edit denied")
		} else {
			h.require(string(reply.Result) == tc.result, "configuration defaults")
		}
	}
}
