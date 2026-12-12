package protocol

import (
	"fmt"
	"slices"
	"strings"
)

const GraphEvidenceFence = "```biv-evidence"

type GraphEvidencePlan struct {
	RequiredInputs []string `json:"required_inputs"`
	ArtifactPaths  []string `json:"artifact_paths,omitempty"`
	AnchorCeiling  bool     `json:"anchor_ceiling,omitempty"`
}

func (p GraphEvidencePlan) validate(scope EvidenceScope) error {
	contains := func(name string, parents []string) bool {
		return slices.ContainsFunc(parents, func(parent string) bool {
			return parent == "." || name == parent || strings.HasPrefix(name, parent+"/")
		})
	}
	for _, name := range append(slices.Clone(p.RequiredInputs), p.ArtifactPaths...) {
		effectiveArtifact := scope.TemplateSHA256 != "" && slices.Contains(p.ArtifactPaths, name)
		if !effectiveArtifact && !contains(name, scope.Paths) || contains(name, scope.Exclude) {
			return fmt.Errorf("%w: graph evidence path %q is outside the selected ceiling", ErrInvalid, name)
		}
	}
	for _, artifact := range p.ArtifactPaths {
		folded := strings.ToLower(artifact)
		if artifact == "." ||
			slices.ContainsFunc(p.RequiredInputs, func(input string) bool {
				input = strings.ToLower(input)
				return input == folded || strings.HasPrefix(input, folded+"/")
			}) {
			return fmt.Errorf("%w: an artifact cannot hide an explicit input", ErrInvalid)
		}
	}
	return nil
}

func ParseGraphEvidence(text string, scope EvidenceScope) (*GraphEvidencePlan, error) {
	if !strings.Contains(text, GraphEvidenceFence) {
		return nil, nil
	}
	var block struct {
		Version int `json:"version"`
		GraphEvidencePlan
	}
	if err := ParseGoalBlock(text, GraphEvidenceFence, &block); err != nil {
		return nil, err
	}
	if block.Version != 1 {
		return nil, fmt.Errorf("%w: evidence plan version must be 1", ErrInvalid)
	}
	if block.AnchorCeiling {
		return nil, fmt.Errorf("%w: baseline coverage is selected by the client", ErrInvalid)
	}
	scope.GraphPlan = &block.GraphEvidencePlan
	if err := scope.Validate(); err != nil {
		return nil, err
	}
	return scope.GraphPlan, nil
}

func EvidencePlanInstructions() string {
	return " Before the final plan, include one " + GraphEvidenceFence +
		` block: {"version":1,"required_inputs":["path/to/relevant/source"],"artifact_paths":[]}. ` +
		"Use clean literal workspace-relative paths grounded in your actual project observations. " +
		"Required inputs are the files or folders the requested checks depend on, including relevant source, configuration and dependencies, not every file in the repository. " +
		"Include the target document for a document change. Use [] only when no additional required inputs were observed. " +
		"Artifact paths are observed non-deliverable build/cache or repository-administration roots, never source, an explicit input file or a write target. " +
		"They are audited separately, not deleted or silently ignored. Do not guess by folder name or hide a dependency to fit a limit. " +
		"Omit this block for an answer without a plan. It records verification scope and grants no authority."
}
