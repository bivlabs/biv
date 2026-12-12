package protocol

import (
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"time"
)

type SkillRoot struct {
	Scope string `json:"scope"`
	Path  string `json:"path"`
}

type SkillRootStatus struct {
	SkillRoot
	Default    bool   `json:"default"`
	Accessible bool   `json:"accessible"`
	Problem    string `json:"problem,omitempty"`
}

type SkillFinding struct {
	Code    string `json:"code"`
	Field   string `json:"field"`
	Message string `json:"message"`
}

type SkillCatalogEntry struct {
	Descriptor    Skill          `json:"descriptor"`
	Sources       []string       `json:"sources"`
	Findings      []SkillFinding `json:"findings"`
	DeclaredTools []string       `json:"declared_tools"`
	Compatibility string         `json:"compatibility"`
}

type SkillExcludedEntry struct {
	Scope  string `json:"scope"`
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type SkillSelectionCheck struct {
	Scope          string `json:"scope"`
	ID             string `json:"id"`
	ExpectedSHA256 string `json:"expected_sha256"`
	ObservedSHA256 string `json:"observed_sha256,omitempty"`
	Status         string `json:"status"`
	Problem        string `json:"problem,omitempty"`
}

type SkillCheckReport struct {
	ObservedAt        time.Time             `json:"observed_at"`
	Workspace         string                `json:"workspace"`
	Revision          uint64                `json:"revision"`
	Roots             []SkillRootStatus     `json:"roots"`
	Entries           []SkillCatalogEntry   `json:"entries"`
	Excluded          []SkillExcludedEntry  `json:"excluded"`
	ExcludedTruncated bool                  `json:"excluded_truncated"`
	SelectionChecks   []SkillSelectionCheck `json:"selection_checks"`
	raw               json.RawMessage
}

type SkillReloadRequest struct {
	Workspace        string      `json:"workspace"`
	RequestID        string      `json:"request_id"`
	ExpectedRevision uint64      `json:"expected_revision"`
	ApprovedRoots    []SkillRoot `json:"approved_roots"`
}

type SkillReloadReceipt struct {
	Workspace string    `json:"workspace"`
	RequestID string    `json:"request_id"`
	Revision  uint64    `json:"revision"`
	UpdatedAt time.Time `json:"updated_at"`
	raw       json.RawMessage
}

func (r SkillRoot) Validate() error {
	if (r.Scope != "workspace" && r.Scope != "user") || (DraftKey{Workspace: r.Path}).Validate() != nil {
		return fmt.Errorf("%w: skill root requires user|workspace scope and an absolute canonical core-machine path", ErrInvalid)
	}
	return nil
}

func listedRoot(r SkillRoot) bool {
	return SkillScope(r.Scope) && (DraftKey{Workspace: r.Path}).Validate() == nil
}

func (r SkillReloadRequest) Validate() error {
	if (DraftKey{Workspace: r.Workspace}).Validate() != nil || !skillID.MatchString(r.RequestID) ||
		r.ExpectedRevision == math.MaxUint64 || r.ApprovedRoots == nil || len(r.ApprovedRoots) > 8 {
		return fmt.Errorf("%w: skill reload requires workspace, request ID, available revision and explicit roots (at most eight)", ErrInvalid)
	}
	seen := map[SkillRoot]bool{{Scope: "workspace", Path: filepath.Join(r.Workspace, ".agents", "skills")}: true}
	for _, root := range r.ApprovedRoots {
		if root.Validate() != nil || seen[root] {
			return fmt.Errorf("%w: invalid or duplicate skill root", ErrInvalid)
		}
		if root.Scope == "workspace" {
			relative, err := filepath.Rel(r.Workspace, root.Path)
			if err != nil || !filepath.IsLocal(relative) {
				return fmt.Errorf("%w: workspace skill root must be inside the exact workspace", ErrInvalid)
			}
		}
		seen[root] = true
	}
	return nil
}

func ValidateSkillCheck(workspace, scope string, selected []SkillRef) error {
	if (DraftKey{Workspace: workspace}).Validate() != nil ||
		scope != "" && scope != "all" && !SkillScope(scope) || len(selected) > MaxSkills {
		return fmt.Errorf("%w: invalid skill check workspace, scope or selection count", ErrInvalid)
	}
	seen := make(map[string]bool)
	for _, ref := range selected {
		key := ref.Scope + "/" + ref.ID
		if ref.Validate() != nil || seen[key] {
			return fmt.Errorf("%w: invalid or duplicate selected skill", ErrInvalid)
		}
		seen[key] = true
	}
	return nil
}

func (r SkillCheckReport) Validate() error {
	invalid := fmt.Errorf("%w: invalid skill check report", ErrProtocol)
	if r.ObservedAt.IsZero() || (DraftKey{Workspace: r.Workspace}).Validate() != nil ||
		r.Roots == nil || len(r.Roots) > 10 || r.Entries == nil || len(r.Entries) > 10000 ||
		r.Excluded == nil || len(r.Excluded) > 256 || r.SelectionChecks == nil || len(r.SelectionChecks) > 8 {
		return invalid
	}
	roots := make(map[SkillRoot]bool)
	for _, root := range r.Roots {
		if !listedRoot(root.SkillRoot) || roots[root.SkillRoot] || root.Accessible && root.Problem != "" ||
			!root.Accessible && root.Problem == "" {
			return invalid
		}
		roots[root.SkillRoot] = true
	}
	seen := make(map[string]bool)
	for _, entry := range r.Entries {
		d := entry.Descriptor
		key := d.Scope + "/" + d.ID
		if !listedRoot(SkillRoot{Scope: d.Scope, Path: d.Path}) || !skillID.MatchString(d.ID) ||
			d.Name == "" || d.Bytes < 0 || d.Bytes > 64<<10 || seen[key] ||
			d.Available && (d.Ref().Validate() != nil || d.Problem != "") ||
			!d.Available && (d.Problem == "" || d.Content != nil) ||
			d.SHA256 != "" && d.Ref().Validate() != nil ||
			entry.Sources == nil || len(entry.Sources) == 0 || len(entry.Sources) > 10 ||
			d.Available && len(entry.Sources) != 1 ||
			entry.Findings == nil || len(entry.Findings) > 64<<10 || entry.DeclaredTools == nil || len(entry.DeclaredTools) > 64<<10 {
			return invalid
		}
		seen[key] = true
		sources := make(map[string]bool)
		for _, source := range entry.Sources {
			if (DraftKey{Workspace: source}).Validate() != nil || sources[source] {
				return invalid
			}
			sources[source] = true
		}
		for _, finding := range entry.Findings {
			if finding.Code == "" || finding.Message == "" {
				return invalid
			}
		}
	}
	for _, entry := range r.Excluded {
		key := SkillRoot{Scope: entry.Scope, Path: entry.Path}
		if key.Validate() != nil || entry.Reason == "" {
			return invalid
		}
	}
	seen = make(map[string]bool)
	for _, check := range r.SelectionChecks {
		key := check.Scope + "/" + check.ID
		if (SkillRef{Scope: check.Scope, ID: check.ID, SHA256: check.ExpectedSHA256}).Validate() != nil || seen[key] ||
			check.ObservedSHA256 != "" && (SkillRef{Scope: check.Scope, ID: check.ID, SHA256: check.ObservedSHA256}).Validate() != nil {
			return invalid
		}
		seen[key] = true
		switch check.Status {
		case "match", "changed":
			if check.ObservedSHA256 == "" || check.Problem != "" ||
				(check.Status == "match") != strings.EqualFold(check.ExpectedSHA256, check.ObservedSHA256) {
				return invalid
			}
		case "missing":
			if check.ObservedSHA256 != "" {
				return invalid
			}
		case "unavailable":
			if check.Problem == "" {
				return invalid
			}
		default:
			return invalid
		}
	}
	return nil
}

func (r SkillCheckReport) ValidateFor(workspace, scope string, selected []SkillRef) error {
	if err := r.Validate(); err != nil {
		return err
	}
	invalid := fmt.Errorf("%w: skill check differs from request", ErrProtocol)
	if r.Workspace != workspace || len(r.SelectionChecks) != len(selected) {
		return invalid
	}
	matchesScope := func(value string) bool { return scope == "" || scope == "all" || value == scope }
	for _, root := range r.Roots {
		if !matchesScope(root.Scope) {
			return invalid
		}
	}
	for _, entry := range r.Entries {
		if !matchesScope(entry.Descriptor.Scope) {
			return invalid
		}
	}
	for _, entry := range r.Excluded {
		if !matchesScope(entry.Scope) {
			return invalid
		}
	}
	expected := make(map[string]string, len(selected))
	for _, ref := range selected {
		expected[ref.Scope+"/"+ref.ID] = ref.SHA256
	}
	for _, check := range r.SelectionChecks {
		if hash, ok := expected[check.Scope+"/"+check.ID]; !ok || hash != check.ExpectedSHA256 {
			return invalid
		}
	}
	return nil
}

func skillCatalogFields(data []byte, required ...string) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, fmt.Errorf("%w: skill catalog JSON: %v", ErrProtocol, err)
	}
	for _, name := range required {
		if len(fields[name]) == 0 || string(fields[name]) == "null" {
			return nil, fmt.Errorf("%w: missing skill catalog field %s", ErrProtocol, name)
		}
	}
	return fields, nil
}

func (r *SkillCheckReport) UnmarshalJSON(data []byte) error {
	type fields SkillCheckReport
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("%w: skill check: %v", ErrProtocol, err)
	}
	object, err := skillCatalogFields(data, "observed_at", "workspace", "revision", "roots", "entries", "excluded", "excluded_truncated", "selection_checks")
	if err != nil {
		return err
	}
	for name, required := range map[string][]string{
		"roots":            {"scope", "path", "default", "accessible"},
		"entries":          {"descriptor", "sources", "findings", "declared_tools", "compatibility"},
		"excluded":         {"scope", "path", "reason"},
		"selection_checks": {"scope", "id", "expected_sha256", "status"},
	} {
		var records []json.RawMessage
		if err := json.Unmarshal(object[name], &records); err != nil {
			return fmt.Errorf("%w: skill catalog array", ErrProtocol)
		}
		for _, record := range records {
			entry, err := skillCatalogFields(record, required...)
			if err != nil {
				return err
			}
			if name == "entries" {
				if _, err := skillCatalogFields(entry["descriptor"], "scope", "id", "name", "description", "path", "bytes", "available"); err != nil {
					return err
				}
				var findings []json.RawMessage
				if err := json.Unmarshal(entry["findings"], &findings); err != nil {
					return fmt.Errorf("%w: skill findings", ErrProtocol)
				}
				for _, finding := range findings {
					if _, err := skillCatalogFields(finding, "code", "field", "message"); err != nil {
						return err
					}
				}
			}
		}
	}
	report := SkillCheckReport(value)
	if err := report.Validate(); err != nil {
		return err
	}
	*r = report
	r.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (r SkillCheckReport) MarshalJSON() ([]byte, error) {
	if len(r.raw) == 0 {
		return nil, fmt.Errorf("%w: missing original skill check report", ErrProtocol)
	}
	return r.raw, nil
}

func (r *SkillReloadReceipt) UnmarshalJSON(data []byte) error {
	type fields SkillReloadReceipt
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("%w: skill reload receipt: %v", ErrProtocol, err)
	}
	if _, err := skillCatalogFields(data, "workspace", "request_id", "revision", "updated_at"); err != nil {
		return err
	}
	if (DraftKey{Workspace: value.Workspace}).Validate() != nil || !skillID.MatchString(value.RequestID) ||
		value.Revision == 0 || value.UpdatedAt.IsZero() {
		return fmt.Errorf("%w: invalid skill reload receipt", ErrProtocol)
	}
	*r = SkillReloadReceipt(value)
	r.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (r SkillReloadReceipt) MarshalJSON() ([]byte, error) {
	if len(r.raw) == 0 {
		return nil, fmt.Errorf("%w: missing original skill reload receipt", ErrProtocol)
	}
	return r.raw, nil
}
