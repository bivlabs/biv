package tools

import (
	"encoding/json"
	"strings"

	"github.com/bivlabs/biv/core/internal/provider"
)

func readFileDefinition() provider.Tool {
	return provider.Tool{Name: "read_file", Description: "Read a workspace file by its type. Text in UTF-8, UTF-16 or Korean CP949 comes back as text, up to 1 MiB. A PDF comes back as the text of its pages, at most 20 pages per call: the first 20 unless pages names others, such as \"5\" or \"21-40\". A page without a text layer is named; images:true also attaches pictures of up to 3 of the selected pages, for figures, tables and scans. A picture file (PNG, JPEG, GIF, WebP, HEIC, TIFF or BMP) is attached for you to see, at most 2000 pixels on a side. Word, Excel, PowerPoint, OpenDocument, EPUB, HWP and HWPX files come back as text; pages selects their slides, sheets or chapters, or the parts of a long document, the same way. A Jupyter notebook comes back as its cells with their outputs; images:true attaches up to 3 of its pictures. Other binary files are refused with their type. For plain text use offset_bytes/limit_bytes for a UTF-8 byte range; continue with end_bytes and source_sha256. Do not combine a range with pages/images. For a ranged read, use the returned result_sequence as the committed reading receipt for command observe.basis_sequences; never guess a journal cursor.", Parameters: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"pages":{"type":"string","description":"Pages, slides, sheets, chapters, notebook cells or document parts to read, such as \"5\" or \"2-7\"; at most 20"},"images":{"type":"boolean","description":"also attach pictures of up to 3 selected PDF pages or notebook outputs"},"offset_bytes":{"type":"integer","minimum":0},"limit_bytes":{"type":"integer","minimum":4,"maximum":1048576},"source_sha256":{"type":"string","pattern":"^[a-f0-9]{64}$"}},"required":["path"],"additionalProperties":false}`)}
}

func listFilesDefinition() provider.Tool {
	return provider.Tool{Name: "list_files", Description: "List entries in a workspace directory; use '.' for its root. Pass limit or cursor for JSON entries and next_cursor.", Parameters: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":1000},"cursor":{"type":"string","minLength":1,"maxLength":1024}},"required":["path"],"additionalProperties":false}`)}
}

func searchDefinition(loop bool) provider.Tool {
	def := provider.Tool{Name: "search", Description: "Search decoded UTF-8, UTF-16 or CP949 workspace text with a Go regular expression; return at most 100 matching lines. Pass limit or cursor for JSON matches with decoded byte offsets, source_sha256, skipped reasons and next_cursor. In a git repository files git ignores are skipped; pass an ignored folder or file as path to search it.", Parameters: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"pattern":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":100},"cursor":{"type":"string","minLength":1,"maxLength":1024}},"required":["path","pattern"],"additionalProperties":false}`)}
	if loop {
		def.Description += " Pass context_lines (0 to 5) to see that many lines before and after each match and to learn how many matches the path holds in all (total_matches), how many this result left out (left_out) and whether every file was counted (count_complete)."
		def.Parameters = json.RawMessage(strings.Replace(string(def.Parameters), `"properties":{`, `"properties":{"context_lines":{"type":"integer","minimum":0,"maximum":5},`, 1))
	}
	return def
}

func findFilesDefinition() provider.Tool {
	return provider.Tool{Name: "find_files", Description: "Find workspace files by name. query is a name fragment, a few words or a glob such as *_test.go; every word must appear in the file's path, ignoring case. The best matches come first: a file named by the words before one whose folders hold them. Files git ignores are left out, as in search; path looks only under one workspace folder. At most 50 paths come back, with the total and how many were left out.", Parameters: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","minLength":1,"maxLength":256},"path":{"type":"string","description":"workspace folder to look under; '.' or omitted for the root"}},"required":["query"],"additionalProperties":false}`)}
}

func routeMapDefinition() provider.Tool {
	return provider.Tool{Name: "route_map", Description: "Map HTTP routes that Go code under a workspace directory registers (Handle or HandleFunc with a literal pattern) to the request paths its code names, such as a client's. A path comes from a string literal or a + chain starting with one; each joined value counts as one wildcard and a query string is ignored. Each link is extracted (the same path) or inferred (the same shape once wildcards and format verbs read alike). Pass a narrow prefix such as /v1/quota; a broad map is cut at 32 KiB. The map points at code; open the files before relying on it.", Parameters: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","description":"workspace directory to scan; '.' for the root"},"prefix":{"type":"string","description":"only routes and literals starting with this, for example /v1/"}},"required":["path"],"additionalProperties":false}`)}
}

func writeFileDefinition() provider.Tool {
	return provider.Tool{Name: "write_file", Description: "Atomically create or replace a workspace file, creating missing parent directories inside the workspace.", Parameters: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"content":{"type":"string"}},"required":["path","content"],"additionalProperties":false}`)}
}

func appendFileDefinition() provider.Tool {
	return provider.Tool{Name: "append_file", Description: "Append only new UTF-8 text while preserving existing bytes. Supply the observed current raw SHA-256; a changed target is refused. restore_baseline:true first uses the complete retained original from this goal or run's fixed baseline, then appends, in one atomic write. Empty content with restoration restores the exact original. A null expected hash is allowed only for restoration of a missing file. Use ranged read_file for the current raw hash. read_evidence_file is available only when this run has a retained baseline. The existing parent directory must exist; the resulting file is at most 1 MiB.", Parameters: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"content":{"type":"string"},"expected_sha256":{"type":["string","null"]},"restore_baseline":{"type":"boolean"}},"required":["path","content","expected_sha256"],"additionalProperties":false}`)}
}

func editFileDefinition() provider.Tool {
	return provider.Tool{Name: "edit_file", Description: "Replace exactly one occurrence of old text in a workspace file.", Parameters: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"old":{"type":"string"},"new":{"type":"string"}},"required":["path","old","new"],"additionalProperties":false}`)}
}

func runCommandDefinition(observation bool) provider.Tool {
	commandParameters := `{"type":"object","properties":{"argv":{"type":"array","items":{"type":"string"},"minItems":1},"timeout_seconds":{"type":"integer","minimum":1,"maximum":86400,"description":"Kill deadline in seconds; 1800 when omitted. The run deadline still applies."}},"required":["argv"],"additionalProperties":false}`
	description := "Run an explicitly authorized local command in the workspace. argv is an argument array, not shell text. This is not an OS sandbox."
	if observation {
		observe := `{"type":"object","properties":{"paths":{"type":"array","minItems":1,"maxItems":32,"items":{"type":"string"},"description":"Paths to observe, including command source and destination operands even when a destination does not yet exist."},"graph_plan":{"type":"object","properties":{"required_inputs":{"type":"array","maxItems":32,"items":{"type":"string"}},"artifact_paths":{"type":"array","maxItems":32,"items":{"type":"string"},"description":"Unrelated generated material audited separately from sources. Never include required inputs or command source/destination operands. Use an empty array for a simple file copy."}},"required":["required_inputs"],"additionalProperties":false},"basis_sequences":{"type":"array","maxItems":32,"items":{"type":"integer","minimum":1}},"revises_sequence":{"type":"integer","minimum":1,"description":"Only the outstanding pre-execution observation rejection for the same argv, workspace and timeout. A different command starts a fresh observation; omit this field rather than borrowing its failure."}},"required":["paths","graph_plan"],"additionalProperties":false}`
		commandParameters = strings.Replace(commandParameters, `"properties":{`, `"properties":{"observe":`+observe+`,`, 1)
		description += " Optional observe records the declared source scope before and after this command. artifact_paths means unrelated generated material audited separately, never required inputs or command source/destination operands. For a simple copy, observe both source and destination in paths, keep the source in required_inputs and use artifact_paths:[]; a new destination is still part of the source observation. For basis_sequences, request a ranged read_file with offset_bytes and limit_bytes and use its returned result_sequence; never guess a journal cursor. Artifact classification cites those current read_file result sequences; corrections preserve required sources. revises_sequence only corrects this same argv in the same workspace with unchanged timeout. A different command starts a fresh observation without revises_sequence; never reuse another command's rejection. Without observe, exit status and output alone do not prove file equality or a source-bound check."
	}
	return provider.Tool{Name: "run_command", Description: description, Parameters: json.RawMessage(commandParameters)}
}
