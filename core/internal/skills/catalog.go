package skills

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const MaxBytes = 64 << 10

var (
	ErrInvalid  = errors.New("invalid skill request")
	ErrNotFound = errors.New("skill not found")
	ErrConflict = errors.New("selected skill changed")
	namePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,79}$`)
)

var scopes = []string{"workspace", "user", "pack", "plugin"}

func validScope(scope string) bool { return slices.Contains(scopes, scope) }

func ValidID(id string) bool { return namePattern.MatchString(id) }

type Ref struct {
	Scope  string `json:"scope"`
	ID     string `json:"id"`
	SHA256 string `json:"sha256"`
}

func (r Ref) Validate() error {
	digest, err := hex.DecodeString(r.SHA256)
	if !validScope(r.Scope) || !namePattern.MatchString(r.ID) || err != nil || len(digest) != 32 {
		return ErrInvalid
	}
	return nil
}

type Descriptor struct {
	Scope       string `json:"scope"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"`
	SHA256      string `json:"sha256,omitempty"`
	Bytes       int    `json:"bytes"`
	Available   bool   `json:"available"`
	Problem     string `json:"problem,omitempty"`
}

type Document struct {
	Descriptor
	Content string `json:"content"`
}

type Reference struct {
	Scope   string `json:"scope"`
	ID      string `json:"id"`
	Path    string `json:"path"`
	SHA256  string `json:"sha256"`
	Content string `json:"content"`
}

type Catalog struct {
	UserRoot    string
	store       configStore
	everyFolder bool
}

func (c Catalog) directory(workspace, scope string) (string, error) {
	if !filepath.IsAbs(workspace) || filepath.Clean(workspace) != workspace {
		return "", ErrInvalid
	}
	switch scope {
	case "workspace":
		return filepath.Join(workspace, ".agents", "skills"), nil
	case "user":
		if !filepath.IsAbs(c.UserRoot) || filepath.Clean(c.UserRoot) != c.UserRoot {
			return "", ErrInvalid
		}
		return c.UserRoot, nil
	}
	return "", ErrInvalid
}

func (c Catalog) List(ctx context.Context, workspace, scope string) ([]Descriptor, error) {
	report, _, rootErr, err := c.scan(ctx, workspace, scope)
	if err := errors.Join(rootErr, err); err != nil {
		return nil, err
	}
	result := make([]Descriptor, 0, len(report.Entries))
	for _, entry := range report.Entries {
		result = append(result, entry.Descriptor)
	}
	return result, nil
}

func (c Catalog) Get(ctx context.Context, workspace, scope, id string) (Document, error) {
	if !validScope(scope) || !namePattern.MatchString(id) {
		return Document{}, ErrInvalid
	}
	report, docs, rootErr, err := c.scan(ctx, workspace, scope)
	if err := errors.Join(rootErr, err); err != nil {
		return Document{}, err
	}
	for _, entry := range report.Entries {
		if entry.Descriptor.ID == id {
			if len(entry.Sources) > 1 {
				return Document{}, fmt.Errorf("%w: ambiguous %s/%s", ErrConflict, scope, id)
			}
			if !entry.Descriptor.Available {
				return Document{}, fmt.Errorf("%w: %s", ErrInvalid, entry.Descriptor.Problem)
			}
			return docs[scope+"/"+id], nil
		}
	}
	return Document{}, ErrNotFound
}

func (c Catalog) Resolve(ctx context.Context, workspace string, refs []Ref) ([]Document, error) {
	if err := ValidateSelection(refs); err != nil {
		return nil, err
	}
	var result []Document
	for _, ref := range refs {
		doc, err := c.Get(ctx, workspace, ref.Scope, ref.ID)
		if err != nil {
			return nil, err
		}
		if !strings.EqualFold(doc.SHA256, ref.SHA256) {
			return nil, fmt.Errorf("%w: %s/%s; inspect and select its new hash", ErrConflict, ref.Scope, ref.ID)
		}
		result = append(result, doc)
	}
	return result, nil
}

func ValidateSelection(refs []Ref) error {
	return ValidateRefs(refs, 8)
}

func ValidateRefs(refs []Ref, limit int) error {
	if len(refs) > limit {
		return fmt.Errorf("%w: at most %d skill references", ErrInvalid, limit)
	}
	seen := make(map[string]bool)
	for _, ref := range refs {
		if err := ref.Validate(); err != nil || seen[ref.Scope+"/"+ref.ID] {
			return ErrInvalid
		}
		seen[ref.Scope+"/"+ref.ID] = true
	}
	return nil
}

func (c Catalog) ReadReference(ctx context.Context, workspace string, selected Ref, path string) (Reference, error) {
	doc, err := c.Get(ctx, workspace, selected.Scope, selected.ID)
	if err != nil {
		return Reference{}, err
	}
	return c.ReadProjectedReference(ctx, workspace, Document{Descriptor: Descriptor{
		Scope: selected.Scope, ID: selected.ID, SHA256: selected.SHA256, Path: doc.Path}}, path)
}

func (c Catalog) ReadProjectedReference(ctx context.Context, workspace string, selected Document, path string) (Reference, error) {
	ref := Ref{Scope: selected.Scope, ID: selected.ID, SHA256: selected.SHA256}
	if !filepath.IsLocal(path) || filepath.Clean(path) != path || path == "." || len(path) > 1024 ||
		strings.ContainsRune(path, 0) || ref.Validate() != nil {
		return Reference{}, ErrInvalid
	}
	current, err := c.Get(ctx, workspace, selected.Scope, selected.ID)
	if err != nil {
		return Reference{}, err
	}
	if current.Path != selected.Path || !strings.EqualFold(current.SHA256, selected.SHA256) {
		return Reference{}, ErrConflict
	}
	root, err := openLocation(workspace, Root{Scope: selected.Scope, Path: filepath.Dir(selected.Path)})
	if err != nil {
		return Reference{}, err
	}
	doc, err := readText(ctx, root, "SKILL.md")
	if err != nil || !strings.EqualFold(digest(doc), selected.SHA256) {
		return Reference{}, errors.Join(ErrConflict, err, root.Close())
	}
	text, readErr := readText(ctx, root, path)
	if err := errors.Join(readErr, root.Close()); err != nil {
		return Reference{}, err
	}
	return Reference{Scope: selected.Scope, ID: selected.ID, Path: path, SHA256: digest(text), Content: text}, nil
}

func digest(text string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(text))) }

func (c Catalog) Configured() bool { return c.store != nil }
