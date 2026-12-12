package skills

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"
)

func (c Catalog) scan(ctx context.Context, workspace, scope string) (CheckReport, map[string]Document, error, error) {
	roots, revision, err := c.locations(workspace, scope)
	if err != nil {
		return CheckReport{}, nil, nil, err
	}
	report := CheckReport{ObservedAt: time.Now().UTC(), Workspace: workspace, Revision: revision,
		Roots: roots, Entries: []Entry{}, Excluded: []ExcludedEntry{}, SelectionChecks: []SelectionCheck{}}
	documents, indices := map[string]Document{}, map[string]int{}
	var rootErrors error
	for i := range report.Roots {
		location := &report.Roots[i]
		if err := ctx.Err(); err != nil {
			return CheckReport{}, nil, nil, err
		}
		if location.Problem != "" {
			continue
		}
		if !location.Default {
			resolved, err := filepath.EvalSymlinks(location.Path)
			if err == nil && resolved != location.Path {
				err = fmt.Errorf("%w: approved root source changed", ErrConflict)
			}
			if err != nil {
				location.Problem = err.Error()
				rootErrors = errors.Join(rootErrors, err)
				continue
			}
		}
		root, err := openLocation(workspace, location.Root)
		if err != nil {
			location.Problem = err.Error()
			if errors.Is(err, os.ErrNotExist) {
				location.Problem = "not found"
			} else {
				rootErrors = errors.Join(rootErrors, err)
			}
			continue
		}
		entries, err := listRoot(root)
		if err != nil {
			location.Problem = err.Error()
			report.exclude(location.Root, location.Path, err.Error())
			rootErrors = errors.Join(rootErrors, err, root.Close())
			continue
		}
		location.Accessible = true
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return CheckReport{}, nil, nil, errors.Join(err, root.Close())
			}
			path := filepath.Join(location.Path, entry.Name())
			if !namePattern.MatchString(entry.Name()) {
				report.exclude(location.Root, path, "invalid skill ID (1-80 ASCII letters, digits, dot, underscore, hyphen; first alphanumeric)")
				continue
			}
			if !entry.IsDir() && entry.Type()&os.ModeSymlink == 0 {
				report.exclude(location.Root, path, "only immediate child directories containing SKILL.md are discovered")
				continue
			}
			doc, readErr := readDocument(ctx, root, Root{Scope: location.Scope, Path: path})
			if errors.Is(readErr, os.ErrNotExist) {
				report.exclude(location.Root, path, "SKILL.md not found")
				continue
			}
			item := Entry{Descriptor: doc.Descriptor, Sources: []string{filepath.Join(path, "SKILL.md")},
				Findings: []Finding{}, DeclaredTools: []string{}}
			if readErr != nil {
				item.Descriptor = Descriptor{Scope: location.Scope, ID: entry.Name(), Name: entry.Name(),
					Path: filepath.Join(path, "SKILL.md"), Problem: readErr.Error()}
				item.Findings = append(item.Findings, Finding{Code: "unavailable", Field: "", Message: readErr.Error()})
			} else {
				item.Findings, item.DeclaredTools, item.Compatibility = inspectMetadata(doc.Content, entry.Name())
			}
			key := location.Scope + "/" + entry.Name()
			if index, exists := indices[key]; exists {
				prior := &report.Entries[index]
				prior.Sources = append(prior.Sources, item.Sources...)
				prior.Descriptor = Descriptor{Scope: location.Scope, ID: entry.Name(), Name: entry.Name(),
					Path: prior.Sources[0], Problem: "ambiguous same-scope skill ID"}
				prior.Findings = []Finding{{Code: "ambiguous_id", Field: "id", Message: "multiple roots contain this scope/ID; none is selected"}}
				prior.DeclaredTools, prior.Compatibility = []string{}, ""
				delete(documents, key)
				continue
			}
			indices[key] = len(report.Entries)
			report.Entries = append(report.Entries, item)
			if readErr == nil {
				documents[key] = doc
			}
		}
		if err := root.Close(); err != nil {
			return CheckReport{}, nil, nil, err
		}
	}
	sort.Slice(report.Entries, func(i, j int) bool {
		a, b := report.Entries[i].Descriptor, report.Entries[j].Descriptor
		if a.Scope != b.Scope {
			return slices.Index(scopes, a.Scope) < slices.Index(scopes, b.Scope)
		}
		return a.ID < b.ID
	})
	return report, documents, rootErrors, nil
}

func (r *CheckReport) exclude(root Root, path, reason string) {
	if len(r.Excluded) == 256 {
		r.ExcludedTruncated = true
		return
	}
	r.Excluded = append(r.Excluded, ExcludedEntry{Scope: root.Scope, Path: path, Reason: reason})
}

func readDocument(ctx context.Context, root *os.Root, source Root) (Document, error) {
	id := filepath.Base(source.Path)
	relative := filepath.Join(id, "SKILL.md")
	content, err := readText(ctx, root, relative)
	if err != nil {
		return Document{}, err
	}
	directory, err := filepath.EvalSymlinks(source.Path)
	if err != nil {
		return Document{}, err
	}
	path := filepath.Join(directory, "SKILL.md")
	confined, err := root.Stat(relative)
	if err != nil {
		return Document{}, err
	}
	resolved, err := os.Stat(path)
	if err != nil || !os.SameFile(confined, resolved) {
		return Document{}, errors.Join(ErrConflict, err)
	}
	name, description := metadata(content, id)
	return Document{Descriptor: Descriptor{Scope: source.Scope, ID: id, Name: name, Description: description,
		Path: path, SHA256: digest(content), Bytes: len(content), Available: true}, Content: content}, nil
}
