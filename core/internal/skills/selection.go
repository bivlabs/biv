package skills

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type DescriptionError struct {
	Scope, ID, Reason string
}

func (e *DescriptionError) Error() string {
	return fmt.Sprintf("%v: %s/%s description unsupported: %s", ErrInvalid, e.Scope, e.ID, e.Reason)
}

func (e *DescriptionError) Unwrap() error { return ErrInvalid }

func SelectionMetadata(doc Document) (Descriptor, error) {
	unsupported := func(reason string) (Descriptor, error) {
		return Descriptor{}, &DescriptionError{Scope: doc.Scope, ID: doc.ID, Reason: reason}
	}
	lines := strings.Split(strings.ReplaceAll(doc.Content, "\r\n", "\n"), "\n")
	if len(lines) == 0 || lines[0] != "---" {
		return unsupported("missing frontmatter description")
	}
	description, found, closed := "", false, false
	for i := 1; i < len(lines) && i <= 256; i++ {
		if lines[i] == "---" {
			closed = true
			break
		}
		key, value, ok := strings.Cut(lines[i], ":")
		if !ok || key != "description" {
			continue
		}
		if found {
			return unsupported("duplicate description")
		}
		found = true
		value = strings.TrimSpace(value)
		if value == ">" || value == "|" || value == ">-" || value == "|-" {
			var pieces []string
			for i+1 < len(lines) && i < 256 && (strings.HasPrefix(lines[i+1], " ") || strings.HasPrefix(lines[i+1], "\t")) {
				i++
				pieces = append(pieces, strings.TrimSpace(lines[i]))
			}
			value = strings.Join(pieces, " ")
		} else {
			if value == "" || strings.ContainsRune("[{&*!`|>", rune(value[0])) {
				return unsupported("expected a simple scalar or folded block")
			}
			if value[0] == '"' || value[0] == '\'' {
				if len(value) < 2 || value[len(value)-1] != value[0] ||
					strings.ContainsRune(value[1:len(value)-1], rune(value[0])) || strings.Contains(value, "\\") {
					return unsupported("quoted descriptions require matching simple quotes without escapes")
				}
				value = value[1 : len(value)-1]
			} else {
				if value == "null" || value == "~" || value == "true" || value == "false" || strings.Contains(value, ": ") {
					return unsupported("description must be text")
				}
				if _, err := strconv.ParseFloat(value, 64); err == nil {
					return unsupported("description must be text")
				}
				if text, _, ok := strings.Cut(value, " #"); ok {
					value = text
				}
			}
			if i+1 < len(lines) && (strings.HasPrefix(lines[i+1], " ") || strings.HasPrefix(lines[i+1], "\t")) {
				return unsupported("multiline scalar descriptions require a folded block")
			}
		}
		description = strings.TrimSpace(value)
	}
	if !closed || !found || description == "" {
		return unsupported("a nonempty description and closing delimiter within 256 lines are required")
	}
	if len(description) > 4096 || strings.ContainsRune(description, 0) || len(doc.Name) > 256 || strings.ContainsRune(doc.Name, 0) {
		return unsupported("name exceeds 256 bytes or description exceeds 4096 bytes, or contains NUL")
	}
	descriptor := doc.Descriptor
	descriptor.Description = description
	return descriptor, nil
}

func (c Catalog) Activate(ctx context.Context, workspace string, selected Descriptor) (Document, error) {
	if err := (Ref{Scope: selected.Scope, ID: selected.ID, SHA256: selected.SHA256}).Validate(); err != nil {
		return Document{}, err
	}
	locations, _, err := c.locations(workspace, selected.Scope)
	if err != nil {
		return Document{}, err
	}
	var source *Root
	for _, location := range locations {
		if err := ctx.Err(); err != nil {
			return Document{}, err
		}
		if location.Problem != "" {
			continue
		}
		if !location.Default {
			resolved, err := filepath.EvalSymlinks(location.Path)
			if err != nil || resolved != location.Path {
				return Document{}, errors.Join(ErrConflict, err)
			}
		}
		root, err := openLocation(workspace, location.Root)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return Document{}, err
		}
		_, statErr := root.Stat(filepath.Join(selected.ID, "SKILL.md"))
		if err := root.Close(); err != nil {
			return Document{}, err
		}
		if errors.Is(statErr, os.ErrNotExist) {
			continue
		}
		if statErr != nil {
			return Document{}, statErr
		}
		if source != nil {
			return Document{}, fmt.Errorf("%w: ambiguous %s/%s", ErrConflict, selected.Scope, selected.ID)
		}
		copy := location.Root
		source = &copy
	}
	if source == nil {
		return Document{}, ErrNotFound
	}
	directory, err := filepath.EvalSymlinks(filepath.Join(source.Path, selected.ID))
	if err != nil || filepath.Join(directory, "SKILL.md") != selected.Path {
		return Document{}, errors.Join(ErrConflict, err)
	}
	root, err := openLocation(workspace, *source)
	if err != nil {
		return Document{}, err
	}
	info, err := root.Stat(filepath.Join(selected.ID, "SKILL.md"))
	if err != nil || info.Size() != int64(selected.Bytes) {
		return Document{}, errors.Join(ErrConflict, err, root.Close())
	}
	doc, readErr := readDocument(ctx, root, Root{Scope: selected.Scope, Path: filepath.Join(source.Path, selected.ID)})
	if err := errors.Join(readErr, root.Close()); err != nil {
		return Document{}, err
	}
	if doc.Path != selected.Path || !strings.EqualFold(doc.SHA256, selected.SHA256) || len(doc.Content) != selected.Bytes {
		return Document{}, ErrConflict
	}
	return doc, nil
}
