package skills

import (
	"context"
	"errors"
	"strings"
	"time"
)

type Root struct {
	Scope string `json:"scope"`
	Path  string `json:"path"`
}

type RootStatus struct {
	Root
	Default    bool   `json:"default"`
	Accessible bool   `json:"accessible"`
	Problem    string `json:"problem,omitempty"`
}

type Finding struct {
	Code    string `json:"code"`
	Field   string `json:"field"`
	Message string `json:"message"`
}

type Entry struct {
	Descriptor    Descriptor `json:"descriptor"`
	Sources       []string   `json:"sources"`
	Findings      []Finding  `json:"findings"`
	DeclaredTools []string   `json:"declared_tools"`
	Compatibility string     `json:"compatibility"`
}

type ExcludedEntry struct {
	Scope  string `json:"scope"`
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type SelectionCheck struct {
	Scope          string `json:"scope"`
	ID             string `json:"id"`
	ExpectedSHA256 string `json:"expected_sha256"`
	ObservedSHA256 string `json:"observed_sha256,omitempty"`
	Status         string `json:"status"`
	Problem        string `json:"problem,omitempty"`
}

type CheckReport struct {
	ObservedAt        time.Time        `json:"observed_at"`
	Workspace         string           `json:"workspace"`
	Revision          uint64           `json:"revision"`
	Roots             []RootStatus     `json:"roots"`
	Entries           []Entry          `json:"entries"`
	Excluded          []ExcludedEntry  `json:"excluded"`
	ExcludedTruncated bool             `json:"excluded_truncated"`
	SelectionChecks   []SelectionCheck `json:"selection_checks"`
}

func (c Catalog) Check(ctx context.Context, workspace, scope string, selected []Ref) (CheckReport, error) {
	if scope != "" && scope != "all" && !validScope(scope) {
		return CheckReport{}, ErrInvalid
	}
	if err := ValidateSelection(selected); err != nil {
		return CheckReport{}, err
	}
	report, docs, _, err := c.scan(ctx, workspace, "all")
	if err != nil {
		return CheckReport{}, err
	}
	for _, ref := range selected {
		check := SelectionCheck{Scope: ref.Scope, ID: ref.ID, ExpectedSHA256: ref.SHA256, Status: "missing"}
		key := ref.Scope + "/" + ref.ID
		for _, entry := range report.Entries {
			if entry.Descriptor.Scope+"/"+entry.Descriptor.ID != key {
				continue
			}
			check.Status, check.Problem = "unavailable", entry.Descriptor.Problem
			if doc, ok := docs[key]; ok && entry.Descriptor.Available {
				check.ObservedSHA256, check.Status = doc.SHA256, "changed"
				if strings.EqualFold(doc.SHA256, ref.SHA256) {
					check.Status = "match"
				}
			}
		}
		if check.Status != "unavailable" {
			for _, root := range report.Roots {
				if root.Scope == ref.Scope && !root.Accessible && root.Problem != "not found" {
					check.Status, check.Problem = "unavailable", root.Problem
				}
			}
		}
		report.SelectionChecks = append(report.SelectionChecks, check)
	}
	if scope != "" && scope != "all" {
		roots, entries, excluded := []RootStatus{}, []Entry{}, []ExcludedEntry{}
		for _, root := range report.Roots {
			if root.Scope == scope {
				roots = append(roots, root)
			}
		}
		for _, entry := range report.Entries {
			if entry.Descriptor.Scope == scope {
				entries = append(entries, entry)
			}
		}
		for _, entry := range report.Excluded {
			if entry.Scope == scope {
				excluded = append(excluded, entry)
			}
		}
		report.Roots, report.Entries, report.Excluded = roots, entries, excluded
	}
	return report, nil
}

var ErrConfiguration = errors.New("skill catalog configuration unavailable")
