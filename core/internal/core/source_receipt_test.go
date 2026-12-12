package core

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/research"
)

func TestSourceReadOutputKeepsPageTextQuotable(t *testing.T) {
	text := "Tom & Jerry <3: see [docs](https://example.com/?a=1&b=2) > old notes"
	output, err := receiptOutput(SourceRead{ToolCallID: "call", Result: research.Result{Text: text, Complete: true}})
	if err != nil || !strings.Contains(output, text) {
		t.Fatalf("a quote of the page text is not in the tool result: %s %v", output, err)
	}
	var decoded SourceRead
	if err := json.Unmarshal([]byte(output), &decoded); err != nil || decoded.Result.Text != text || strings.HasSuffix(output, "\n") {
		t.Fatalf("the tool result is not the receipt: %q %v", output, err)
	}
}

func TestReadSourceOffersPageMarkup(t *testing.T) {
	tools := researchDefinitions(Request{Research: true})
	if len(tools) != 1 || tools[0].Name != "read_source" {
		t.Fatalf("research tools: %+v", tools)
	}
	var schema struct {
		Properties map[string]struct {
			Type string `json:"type"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	if err := json.Unmarshal(tools[0].Parameters, &schema); err != nil || schema.Properties["raw"].Type != "boolean" ||
		schema.Properties["url"].Type != "string" || schema.Properties["pages"].Type != "string" || len(schema.Required) != 1 {
		t.Fatalf("read_source arguments: %s %v", tools[0].Parameters, err)
	}
}

func TestMemoryCountsEveryWebToolAsExternal(t *testing.T) {
	request := Request{Research: true, Browser: &browser.Policy{Modes: []string{"search", "fresh", "local"}}}
	tools := append(append(researchDefinitions(request), browserDefinitions(request)...), pageDefinitions(request, false)...)
	names := map[string]bool{}
	for _, tool := range tools {
		names[tool.Name] = true
	}
	if !names["read_source"] || !names["read_page"] || !names["browser_open"] || !names["observe_html"] {
		t.Fatalf("the request did not offer the research and browser tools: %v", names)
	}
	for name := range names {
		if web := webTools[name]; web == (name == "observe_html") {
			t.Errorf("%s: counted as a web tool for memory sources: %v", name, web)
		}
	}
}
