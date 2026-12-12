package openai

import (
	"encoding/json"

	"github.com/bivlabs/biv/core/internal/provider"
)

const webSearchCall = "web_search_call"

type citation struct {
	URL   string `json:"url"`
	Title string `json:"title,omitempty"`
	Text  string `json:"text,omitempty"`
}

type searchResult struct {
	Status    string          `json:"status"`
	Action    json.RawMessage `json:"action,omitempty"`
	Citations []citation      `json:"citations,omitempty"`
}

func searchArguments(item outputItem) json.RawMessage {
	if jsonObject(item.Action) {
		return item.Action
	}
	return json.RawMessage(`{}`)
}

func hostedSearch(item outputItem, citations []citation) (provider.HostedCall, error) {
	if item.ID == "" {
		return provider.HostedCall{}, protocolFailure("web search call has no id")
	}
	status := item.Status
	if status == "" {
		status = "completed"
	}
	result, err := json.Marshal(searchResult{Status: status, Action: item.Action, Citations: citations})
	if err != nil {
		return provider.HostedCall{}, protocolFailure("web search action is invalid")
	}
	return provider.HostedCall{
		Call:   provider.ToolCall{ID: item.ID, Name: webSearch, Arguments: searchArguments(item), Hosted: true},
		Result: string(result), Failed: status != "completed",
	}, nil
}

func cited(state *outputState) []citation {
	var citations []citation
	seen := map[citation]bool{}
	for index, part := range state.item.Content {
		text := []rune(state.parts[index])
		for _, note := range part.Annotations {
			if note.Type != "url_citation" || note.URL == "" {
				continue
			}
			found := citation{URL: note.URL, Title: note.Title}
			if 0 <= note.Start && note.Start < note.End && note.End <= len(text) {
				found.Text = string(text[note.Start:note.End])
			}
			if !seen[found] {
				seen[found] = true
				citations = append(citations, found)
			}
		}
	}
	return citations
}
