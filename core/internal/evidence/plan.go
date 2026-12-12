package evidence

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

func literalList(paths []string) ([]string, error) {
	if len(paths) > MaxScopePaths {
		return nil, fmt.Errorf("%w: more than %d literal roots", ErrScope, MaxScopePaths)
	}
	for _, p := range paths {
		if !validPath(p) {
			return nil, fmt.Errorf("%w: invalid literal path %q", ErrScope, p)
		}
	}
	paths = slices.Clone(paths)
	slices.Sort(paths)
	return slices.Compact(paths), nil
}

func normalizePlan(plan GraphPlan) (GraphPlan, error) {
	if plan.RequiredInputs == nil {
		return GraphPlan{}, fmt.Errorf("%w: graph_plan requires required_inputs", ErrScope)
	}
	inputs, err := literalList(plan.RequiredInputs)
	if err != nil {
		return GraphPlan{}, err
	}
	arts, err := literalList(plan.ArtifactPaths)
	if err != nil {
		return GraphPlan{}, err
	}
	for _, a := range arts {
		if a == "." {
			return GraphPlan{}, fmt.Errorf("%w: workspace cannot be an artifact", ErrScope)
		}
		for _, i := range inputs {
			if within(strings.ToLower(i), strings.ToLower(a)) {
				return GraphPlan{}, fmt.Errorf("%w: input %q inside artifact %q", ErrScope, i, a)
			}
		}
	}
	plan.RequiredInputs, plan.ArtifactPaths = inputs, arts
	return plan, nil
}

func Resolve(template Scope, inputs, writes []string, broad bool) (Scope, error) {
	template, err := Normalize(template)
	if err != nil {
		return Scope{}, err
	}
	if template.GraphPlan == nil {
		return Scope{}, fmt.Errorf("%w: evidence inputs require graph_plan", ErrScope)
	}
	if template.TemplateSHA256 != "" {
		return Scope{}, fmt.Errorf("%w: template_sha256 is assigned only at graph admission", ErrScope)
	}
	for _, paths := range [][]string{inputs, writes, template.GraphPlan.RequiredInputs, template.GraphPlan.ArtifactPaths} {
		for _, p := range paths {
			if !validPath(p) || !slices.ContainsFunc(template.Paths, func(r string) bool { return within(p, r) }) {
				return Scope{}, fmt.Errorf("%w: %q outside evidence ceiling", ErrScope, p)
			}
		}
	}
	required := append(slices.Clone(template.GraphPlan.RequiredInputs), inputs...)
	slices.Sort(required)
	required = slices.Compact(required)
	plan, err := normalizePlan(GraphPlan{RequiredInputs: required, ArtifactPaths: template.GraphPlan.ArtifactPaths})
	if err != nil {
		return Scope{}, err
	}
	for _, w := range writes {
		for _, a := range plan.ArtifactPaths {
			x, y := strings.ToLower(w), strings.ToLower(a)
			if within(x, y) || within(y, x) {
				return Scope{}, fmt.Errorf("%w: write path %q overlaps artifact %q", ErrScope, w, a)
			}
		}
	}
	paths := append(slices.Clone(required), writes...)
	if broad || template.GraphPlan.AnchorCeiling || len(paths) == 0 {
		paths = append(paths, template.Paths...)
	}
	slices.Sort(paths)
	raw, err := json.Marshal(template)
	if err != nil {
		return Scope{}, err
	}
	return Normalize(Scope{Paths: slices.Compact(paths), GraphPlan: template.GraphPlan, TemplateSHA256: digest(raw)})
}
