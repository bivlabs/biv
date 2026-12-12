package tools

import (
	"encoding/json"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
)

const processReferenceList = 8

func loopProcessDefinitions() []provider.Tool {
	defs := processDefinitions()
	var loop []provider.Tool
	for _, def := range defs {
		switch def.Name {
		case "process_start":
			def.Description += " Give label a few words naming what it runs, such as dev server, to check on it later by those words."
			def.Parameters = json.RawMessage(strings.Replace(string(def.Parameters), `"properties":{`,
				`"properties":{"label":{"type":"string","minLength":1,"maxLength":80},`, 1))
		case "process_read", "process_wait":
			def.Description += " Name the process by id, or by ref: words from its label or command, such as the words the user used for it. " +
				"When several processes fit, nothing is read and candidates names each; when none fits, candidates lists this conversation's processes."
			def.Parameters = json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"},"ref":{"type":"string","minLength":1,"maxLength":200},"after":{"type":"integer","minimum":0}},"required":["after"],"additionalProperties":false}`)
		case "process_cancel":
			def.Description += " Name the process by id, or by ref: words from its label or command, such as the words the user used for it. " +
				"For that or it, pass the id of the newest process this conversation started or read. When several processes fit or none does, " +
				"nothing stops and candidates names them; a process that already ended is not stopped, and its state and exit code are returned."
			def.Parameters = json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"},"ref":{"type":"string","minLength":1,"maxLength":200}},"additionalProperties":false}`)
		default:
			continue
		}
		loop = append(loop, def)
	}
	return loop
}

type processCandidate struct {
	ID        string          `json:"id"`
	Label     string          `json:"label,omitempty"`
	Command   []string        `json:"command"`
	State     processes.State `json:"state"`
	ExitCode  *int            `json:"exit_code"`
	CreatedAt time.Time       `json:"created_at"`
}

func (e Executor) processReference(ref string) (string, string, error) {
	want := processWords(ref)
	var own, fits, exact []processes.Record
	for _, record := range e.Processes.List() {
		if record.Owner.SessionID != e.ProcessOwner.SessionID {
			continue
		}
		own = append(own, record)
		label := processWords(record.Request.Label)
		if len(label) != 0 && slices.Equal(label, want) {
			exact = append(exact, record)
		}
		words := append(label, processWords(strings.Join(record.Request.Argv, " "))...)
		if !slices.ContainsFunc(want, func(w string) bool { return !slices.Contains(words, w) }) {
			fits = append(fits, record)
		}
	}
	if len(exact) != 0 {
		fits = exact
	}
	fits = processNewestRuns(fits)
	if len(fits) == 1 {
		return fits[0].ID, "", nil
	}
	result := struct {
		Reference  string             `json:"reference"`
		Candidates []processCandidate `json:"candidates"`
	}{"ambiguous", []processCandidate{}}
	if len(fits) == 0 {
		result.Reference, fits = "none", own
		slices.Reverse(fits)
		fits = fits[:min(len(fits), processReferenceList)]
	}
	for _, record := range fits {
		result.Candidates = append(result.Candidates, processCandidate{record.ID, record.Request.Label,
			record.Request.Argv, record.State, record.ExitCode, record.CreatedAt})
	}
	data, err := json.Marshal(result)
	return "", string(data), err
}

func processNewestRuns(records []processes.Record) []processes.Record {
	var newest []processes.Record
	seen := map[string]bool{}
	for _, record := range slices.Backward(records) {
		key := record.Request.Label + "\x00" + strings.Join(record.Request.Argv, "\x00")
		if !seen[key] {
			seen[key] = true
			newest = append(newest, record)
		}
	}
	return newest
}

func processWords(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}
