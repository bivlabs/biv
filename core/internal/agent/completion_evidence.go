package agent

import (
	"encoding/json"
	"maps"
	"path"
	"path/filepath"
	"strings"

	"github.com/bivlabs/biv/core/internal/provider"
)

type auditWrite struct {
	id, name string
	args     struct {
		Path    string `json:"path"`
		Content string `json:"content"`
		Old     string `json:"old"`
		New     string `json:"new"`
	}
}

type CompletionEvidence struct {
	Answer string
	Passed map[string]bool
	calls  map[string]provider.ToolCall
	writes []auditWrite

	renameBreaks []renameBreak
}

func NewCompletionEvidence() *CompletionEvidence {
	return &CompletionEvidence{Passed: map[string]bool{}, calls: map[string]provider.ToolCall{}}
}

func (a *CompletionEvidence) Observe(kind string, final bool, message *provider.Message, call *provider.ToolCall) bool {
	switch {
	case final && message != nil:
		a.Answer = message.Content
	case kind == "tool_started" && call != nil:
		a.calls[call.ID] = *call
	case kind == "message" && message != nil && message.Role == provider.ToolRole && !message.IsError:
		started, ok := a.calls[message.ToolCallID]
		if !ok {
			return false
		}
		switch call := started; call.Name {
		case "run_command":
			var args struct {
				Argv []string `json:"argv"`
			}
			var result struct {
				ExitCode *int `json:"exit_code"`
			}
			if json.Unmarshal(call.Arguments, &args) == nil && json.Unmarshal([]byte(message.Content), &result) == nil &&
				result.ExitCode != nil && *result.ExitCode == 0 {
				kinds := CommandKinds(args.Argv)
				for kind := range kinds {
					a.Passed[kind] = true
				}
				a.renameChecked(kinds, args.Argv)
				return len(kinds) != 0
			}
		case "rename_symbol":
			a.renameReply(message.Content)
		case "lsp_query":
			a.renameDiagnosed(message.Content)
		case "write_file", "edit_file", "append_file":
			write := auditWrite{id: call.ID, name: call.Name}
			if json.Unmarshal(call.Arguments, &write.args) == nil {
				a.writes = append(a.writes, write)
			}
		}
	}
	return false
}

type FileChanges struct {
	Path          string
	added         map[string]int
	appendBase    map[string]int
	hasAppendBase bool
}

func (a *CompletionEvidence) FileChanges(replaced map[string]map[string]int) []FileChanges {
	var order []string
	added, written := map[string]map[string]int{}, map[string]string{}
	appendBase := map[string]map[string]int{}
	for _, write := range a.writes {
		name := path.Clean(filepath.ToSlash(write.args.Path))
		if added[name] == nil {
			added[name] = map[string]int{}
			order = append(order, name)
			if write.name == "append_file" {
				if before, ok := replaced[write.id]; ok {
					appendBase[name] = before
				}
			}
		}
		if write.name == "append_file" {
			addLines(added[name], write.args.Content, nil)
			if text, ok := written[name]; ok {
				written[name] = text + write.args.Content
			}
			continue
		}
		if write.name == "edit_file" {
			addLines(added[name], write.args.New, lineCounts(write.args.Old))
			if text, ok := written[name]; ok {
				written[name] = strings.Replace(text, write.args.Old, write.args.New, 1)
			}
			continue
		}
		before := replaced[write.id]
		if text, ok := written[name]; ok {
			before = lineCounts(text)
		}
		addLines(added[name], write.args.Content, before)
		written[name] = write.args.Content
	}
	files := make([]FileChanges, 0, len(order))
	for _, name := range order {
		before, ok := appendBase[name]
		files = append(files, FileChanges{Path: name, added: added[name], appendBase: before, hasAppendBase: ok})
	}
	return files
}

func (f FileChanges) Markers(current string, baseline []byte, covered bool) []AuditFinding {
	lines := maps.Clone(f.added)
	switch {
	case covered:
		lines = map[string]int{}
		addLines(lines, current, lineCounts(string(baseline)))
	case f.hasAppendBase:
		lines = map[string]int{}
		addLines(lines, current, f.appendBase)
	}
	return auditMarkers(f.Path, current, lines)
}
