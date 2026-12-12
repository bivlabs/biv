package lsp

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

func advancedMethod(method string) bool {
	switch method {
	case "rename", "code_action", "formatting", "completion":
		return true
	}
	return false
}

func validName(name string) bool {
	return name != "" && len(name) <= 256 && utf8.ValidString(name) && strings.IndexFunc(name, unicode.IsControl) < 0
}

func (q QueryRequest) Validate() error {
	switch q.Method {
	case "definition", "references", "implementation", "callers", "diagnostics", "symbols", "rename", "code_action", "formatting", "completion":
	default:
		return ErrUnsupported
	}
	if !filepath.IsLocal(q.Path) || filepath.Clean(q.Path) != q.Path || q.Path == "." ||
		strings.ContainsRune(q.Path, 0) || !utf8.ValidString(q.Path) || q.Line < 0 || q.Character < 0 {
		return fmt.Errorf("%w: clean relative path and zero-based UTF-16 position required", ErrInvalid)
	}
	if q.Method == "rename" {
		if !validName(q.NewName) {
			return fmt.Errorf("%w: rename needs a nonempty name of at most 256 UTF-8 bytes", ErrInvalid)
		}
	} else if q.NewName != "" {
		return fmt.Errorf("%w: new_name belongs to rename", ErrInvalid)
	}
	if q.Method == "symbols" {
		if !validName(q.Name) || q.Line != 0 || q.Character != 0 || q.IncludeDeclaration {
			return fmt.Errorf("%w: symbols needs a name of at most 256 UTF-8 bytes and no position", ErrInvalid)
		}
	} else if q.Name != "" {
		return fmt.Errorf("%w: name belongs to symbols", ErrInvalid)
	}
	if q.Method == "code_action" {
		if (q.EndLine == nil) != (q.EndCharacter == nil) || len(q.Only) > 32 {
			return fmt.Errorf("%w: paired range end and at most 32 action kinds required", ErrInvalid)
		}
		if q.EndLine != nil && (*q.EndLine < q.Line || *q.EndCharacter < 0 ||
			*q.EndLine == q.Line && *q.EndCharacter < q.Character) {
			return fmt.Errorf("%w: code action range ends before its start", ErrInvalid)
		}
		for _, kind := range q.Only {
			if len(kind) > 128 || !utf8.ValidString(kind) || strings.IndexFunc(kind, unicode.IsControl) >= 0 {
				return fmt.Errorf("%w: invalid code action kind", ErrInvalid)
			}
		}
	} else if q.EndLine != nil || q.EndCharacter != nil || len(q.Only) != 0 {
		return fmt.Errorf("%w: range and only belong to code_action", ErrInvalid)
	}
	if q.Method == "formatting" {
		if q.TabSize < 0 || q.TabSize > 1024 || q.Line != 0 || q.Character != 0 {
			return fmt.Errorf("%w: formatting needs a positive tab size and position 0:0", ErrInvalid)
		}
	} else if q.TabSize != 0 || q.InsertSpaces != nil {
		return fmt.Errorf("%w: formatting options belong to formatting", ErrInvalid)
	}
	if !advancedMethod(q.Method) && len(q.Documents) != 0 || len(q.Documents) > maxDocuments {
		return fmt.Errorf("%w: extra documents belong to advanced queries and are bounded to 64", ErrInvalid)
	}
	if advancedMethod(q.Method) && q.IncludeDeclaration {
		return fmt.Errorf("%w: include_declaration belongs to references", ErrInvalid)
	}
	return nil
}
