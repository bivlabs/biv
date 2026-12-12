package looprules

import (
	"path"
	"strings"

	"github.com/bivlabs/biv/core/internal/agent/artifactcheck"
)

type CompletionFacts struct {
	Checks                []artifactcheck.Receipt
	Keyboard              []artifactcheck.KeyboardOutcome
	Sweep                 []artifactcheck.SweepOutcome
	Kind                  Kind
	AuditFindings         []string
	RenameBroken          []string
	Todos                 []Todo
	WrittenFiles          []string
	PassedCheckAfterWrite bool
	BrowserAvailable      bool
	RenderedAfterWrite    bool
	RepairRounds          int
}

type Gap struct {
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
}

type CompletionVerdict struct {
	Checks         []artifactcheck.Receipt `json:"checks,omitempty"`
	Repair         bool                    `json:"repair"`
	Gaps           []Gap                   `json:"gaps,omitempty"`
	Sources        []SourceClaim           `json:"sources,omitempty"`
	KeyboardPassed []string                `json:"keyboard_passed,omitempty"`
	RenameBroken   []string                `json:"rename_broken,omitempty"`
}

func Complete(f CompletionFacts) CompletionVerdict {
	var gaps []Gap
	for _, finding := range f.AuditFindings {
		gaps = append(gaps, Gap{"audit_finding", finding})
	}
	for _, item := range f.Todos {
		if item.Status != Done && item.Status != Dropped {
			gaps = append(gaps, Gap{"open_todo", item.ID})
		}
	}
	for _, c := range f.Checks {
		if c.Outcome != "pass" {
			gaps = append(gaps, Gap{"artifact_" + c.Outcome, c.ID})
		}
	}
	var passed []string
	for _, k := range f.Keyboard {
		if k.Outcome == "pass" {
			passed = append(passed, k.Target)
		} else {
			gaps = append(gaps, Gap{"keyboard_" + k.Outcome, k.Target})
		}
	}
	for _, s := range f.Sweep {
		gaps = append(gaps, Gap{"sweep_" + s.Outcome, s.Kind})
	}
	if len(f.Checks) == 0 && f.Kind == Change && len(f.WrittenFiles) > 0 && !f.PassedCheckAfterWrite && !f.RenderedAfterWrite {
		gaps = append(gaps, Gap{Code: "missing_check"})
	}
	if len(f.Checks) == 0 && f.BrowserAvailable && !f.RenderedAfterWrite {
		for _, file := range f.WrittenFiles {
			switch strings.ToLower(path.Ext(file)) {
			case ".html", ".css", ".jsx", ".tsx", ".vue", ".svelte":
				gaps = append(gaps, Gap{"missing_rendered_look", file})
				return CompletionVerdict{Repair: f.RepairRounds < 2, Gaps: gaps, KeyboardPassed: passed, RenameBroken: f.RenameBroken}
			}
		}
	}
	return CompletionVerdict{Repair: len(gaps) > 0 && f.RepairRounds < 2, Gaps: gaps, Checks: f.Checks, KeyboardPassed: passed,
		RenameBroken: f.RenameBroken}
}
