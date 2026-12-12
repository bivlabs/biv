package protocol

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
)

type WorkKind string

const WorkPolicyHeader = "\n\nBiv work policy (versioned application instructions):\n"

const browserVerificationInstructions = "When observe_html is advertised, prefer that native tool to inspect an actual static HTML output at the required viewports. It supplies source-bound rendered text and layout observations without a project-specific browser driver. It does not run page scripts, load external resources, test interactions or certify visual quality. Never replace a pinned required command with this observation. " +
	"When a configured Chromium is supplied as runtime capability data, authorized test commands receive its path in BIV_CORE_CHROMIUM. A browser subprocess used by the project's granted tests does not require another model-issued command. " +
	"For a static HTML renderer, test its actual returned HTML in an owned temporary headless profile. Private CDP pipes and fixed-width frames allow requested viewport checks; Page.setDocumentContent and DOMSnapshot.captureSnapshot can obtain browser-computed layout without adding JavaScript to the product or measurement. Do not reconstruct the output or inject corrective styles. " +
	"Create or maintain project-owned browser regression tests when required by the task or its agreed checks, not merely to replace an available native observation tool. Bound browser startup, observation and cleanup inside the test deadline; keep the browser sandbox and block unrelated network activity. Required renderer-backed checks must fail on missing configuration, startup failure or observation failure; never make them optional or skip them. A package-level success must imply its required renderer assertions actually ran. Never attach to the user's browser or profile."

type WorkSelection struct {
	Kind      WorkKind `json:"kind"`
	Rationale string   `json:"rationale"`
}

type WorkPolicy struct {
	Version   int      `json:"version"`
	Kind      WorkKind `json:"kind"`
	Procedure []string `json:"procedure"`
}

var workProcedures = map[WorkKind][]string{
	"general": {
		"Translate the requested outcome into observations that distinguish completion from an unchanged or partially working result.",
		"Inspect the existing interfaces and choose one coherent change at a time. Reuse suitable existing behavior before adding another mechanism.",
		"Separate observed results, unresolved hypotheses and owner choices. Stop at the original criteria and report unrelated opportunities separately.",
	},
	"development": {
		"Locate the existing extension point and preserve its callers, errors and ownership rules before adding the requested behavior.",
		"Implement the smallest complete path through real inputs and outputs. Cover normal use, meaningful boundary values and rejected input without expanding the feature.",
		"Keep tests independent of implementation helpers where that would duplicate the same mistake. Check compatibility and the actual user-facing entry point.",
	},
	"debugging": {
		"Reproduce the reported failure with the smallest discriminating input when execution is granted. Clearly label a static reproduction if the current stage cannot execute.",
		"Trace the wrong result to the responsible state, data or assumption. Test a concrete hypothesis before adding a guard, retry or special case.",
		"Repair that cause and retain a regression which fails on the original behavior. Preserve unrelated behavior and inspect nearby boundaries affected by the same cause.",
	},
	"refactoring": {
		"Identify which observable behavior and public contracts must stay unchanged. Obtain characterizing evidence before restructuring code.",
		"Remove the actual duplication or ownership confusion with the smallest coherent restructuring. Do not combine new features with the refactor.",
		"Compare old and new behavior on representative inputs, including error paths and side effects. A smaller file or a green compilation alone is not equivalence evidence.",
	},
	"ui": {
		"Name the affected user action, relevant states, viewport sizes and accessibility requirements before editing the presentation.",
		"Use the existing visual language and interaction model. Preserve input, focus, navigation and loading/error states while making the requested change.",
		"Render and inspect the actual output when the available tools permit it. Distinguish structural tests from direct visual observations; never claim a screenshot or interaction was checked when it was not.",
		"Check overflow, text wrapping, labels, focus order and state transitions on the requested surfaces. Report unavailable visual evidence explicitly instead of treating source inspection as a visual pass.",
	},
	"research": {
		"Identify the decision this investigation must support, then collect the smallest set of original sources that can distinguish the plausible answers.",
		"Keep source identity, observation time, uncertainty and contradictions visible. Retrieve prior recorded decisions before asking the user to repeat them.",
		"Separate a source's statement from your inference and stay within the requested depth. Apply a verified finding only when the task and current stage permit that action.",
	},
}

func (w WorkSelection) Validate() error {
	if _, found := workProcedures[w.Kind]; !found || strings.TrimSpace(w.Rationale) == "" ||
		len(w.Rationale) > 1024 || strings.IndexFunc(w.Rationale, unicode.IsControl) >= 0 {
		return fmt.Errorf("%w: work requires a known kind and a bounded single-line rationale", ErrPlan)
	}
	return nil
}

func WorkInstructions(work *WorkSelection) (string, error) {
	if work == nil {
		return "", nil
	}
	procedure, found := workProcedures[work.Kind]
	if !found {
		return "", fmt.Errorf("%w: unsupported work policy", ErrPlan)
	}
	if work.Kind == "ui" {
		procedure = append(append([]string(nil), procedure...), browserVerificationInstructions)
	}
	data, err := json.Marshal(WorkPolicy{Version: 1, Kind: work.Kind, Procedure: procedure})
	if err != nil {
		return "", err
	}
	return WorkPolicyHeader + string(data), nil
}
