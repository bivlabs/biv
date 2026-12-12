package agent

import (
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

const RenameBroke = "rename_broke"

type renameBreak struct {
	finding AuditFinding
	message string
}

func (a *CompletionEvidence) renameReply(content string) {
	var reply struct {
		Broken []struct {
			Path    string `json:"path"`
			Line    int    `json:"line"`
			Message string `json:"message"`
		} `json:"broken"`
	}
	if json.Unmarshal([]byte(content), &reply) != nil {
		return
	}
	for _, b := range reply.Broken {
		a.renameBreaks = append(a.renameBreaks, renameBreak{message: b.Message, finding: AuditFinding{Kind: RenameBroke,
			File: filepath.Clean(b.Path), Line: b.Line, Text: clip(b.Message), Reason: clip(b.Message)}})
	}
}

func (a *CompletionEvidence) renameChecked(kinds map[string]bool, argv []string) {
	if !kinds["build"] && !kinds["typecheck"] && !kinds["test"] {
		return
	}
	a.renameBreaks = slices.DeleteFunc(a.renameBreaks, func(b renameBreak) bool { return renameCovers(argv, b.finding.File) })
}

func renameCovers(argv []string, file string) bool {
	tokens := argv
	if shell := path.Base(argv[0]); (shell == "sh" || shell == "bash" || shell == "zsh") && len(argv) >= 3 &&
		strings.HasPrefix(argv[1], "-") && strings.HasSuffix(argv[1], "c") {
		tokens = strings.Fields(argv[2])
	}
	file = filepath.ToSlash(file)
	dir := path.Dir(file)
	for _, token := range tokens {
		token = path.Clean(filepath.ToSlash(token))
		switch {
		case token == file || token == dir:
			return true
		case !strings.HasSuffix(file, ".go"):
		case token == "...":
			return true
		case strings.HasSuffix(token, "/..."):
			if prefix := strings.TrimSuffix(token, "/..."); dir == prefix || strings.HasPrefix(dir, prefix+"/") {
				return true
			}
		}
	}
	return false
}

func (a *CompletionEvidence) renameDiagnosed(content string) {
	var reply struct {
		Result struct {
			Method   string   `json:"method"`
			Lines    []string `json:"lines"`
			Files    []string `json:"files"`
			Loading  bool     `json:"loading"`
			Problems []string `json:"problems"`
		} `json:"result"`
	}
	answer := &reply.Result
	if json.Unmarshal([]byte(content), &reply) != nil || answer.Method != "diagnostics" || answer.Loading ||
		slices.ContainsFunc(answer.Lines, func(line string) bool { return strings.HasPrefix(line, "[diagnostics truncated ") }) {
		return
	}
	a.renameBreaks = slices.DeleteFunc(a.renameBreaks, func(b renameBreak) bool {
		file := b.finding.File
		if !slices.ContainsFunc(answer.Files, func(f string) bool { return filepath.Clean(f) == file }) ||
			slices.ContainsFunc(answer.Problems, func(p string) bool { return strings.HasPrefix(p, file+": ") }) {
			return false
		}
		return !slices.ContainsFunc(answer.Lines, func(line string) bool {
			return strings.HasPrefix(line, file+":") && strings.HasSuffix(line, ": error: "+b.message)
		})
	})
}

func (a *CompletionEvidence) RenameBreaks() []AuditFinding {
	var findings []AuditFinding
	for _, b := range a.renameBreaks {
		findings = append(findings, b.finding)
	}
	return findings
}

func FindingLines(findings []AuditFinding) (lines, renameBroke []string) {
	for _, finding := range findings {
		where := "Final answer"
		if finding.File != "" {
			where = fmt.Sprintf("%s:%d", finding.File, finding.Line)
		}
		line := where + ": " + finding.Reason
		lines = append(lines, line)
		if finding.Kind == RenameBroke {
			renameBroke = append(renameBroke, line)
		}
	}
	return lines, renameBroke
}
