package protocol

import (
	"reflect"
	"testing"
)

func TestGraphEvidencePlanRetainsExplicitInputsAndRejectsHiddenSources(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		ceiling    EvidenceScope
		want       *GraphEvidencePlan
		ok         bool
	}{
		{"legacy reply", "", EvidenceScope{Paths: []string{"."}}, nil, true},
		{"document", `{"version":1,"required_inputs":["docs/ideas.md"],"artifact_paths":[".dev","menubar/.build"]}`,
			EvidenceScope{Paths: []string{"."}}, &GraphEvidencePlan{RequiredInputs: []string{"docs/ideas.md"}, ArtifactPaths: []string{".dev", "menubar/.build"}}, true},
		{"explicit empty", `{"version":1,"required_inputs":[]}`, EvidenceScope{Paths: []string{"."}}, &GraphEvidencePlan{RequiredInputs: []string{}}, true},
		{"missing inputs", `{"version":1}`, EvidenceScope{Paths: []string{"."}}, nil, false},
		{"model cannot select baseline coverage", `{"version":1,"required_inputs":[],"anchor_ceiling":true}`, EvidenceScope{Paths: []string{"."}}, nil, false},
		{"null inputs", `{"version":1,"required_inputs":null}`, EvidenceScope{Paths: []string{"."}}, nil, false},
		{"unknown field", `{"version":1,"required_inputs":[],"ignore_everything":true}`, EvidenceScope{Paths: []string{"."}}, nil, false},
		{"duplicate key", `{"version":1,"required_inputs":[],"required_inputs":["src"]}`, EvidenceScope{Paths: []string{"."}}, nil, false},
		{"wrong version", `{"version":2,"required_inputs":[]}`, EvidenceScope{Paths: []string{"."}}, nil, false},
		{"outside ceiling", `{"version":1,"required_inputs":["src"]}`, EvidenceScope{Paths: []string{"docs"}}, nil, false},
		{"excluded input", `{"version":1,"required_inputs":["src/key"]}`, EvidenceScope{Paths: []string{"."}, Exclude: []string{"src"}}, nil, false},
		{"escaping input", `{"version":1,"required_inputs":["../file"]}`, EvidenceScope{Paths: []string{"."}}, nil, false},
		{"input is artifact", `{"version":1,"required_inputs":["docs"],"artifact_paths":["docs"]}`, EvidenceScope{Paths: []string{"."}}, nil, false},
		{"artifact hides input", `{"version":1,"required_inputs":["src/main.go"],"artifact_paths":["src"]}`, EvidenceScope{Paths: []string{"."}}, nil, false},
		{"artifact aliases input by case", `{"version":1,"required_inputs":["Src/main.go"],"artifact_paths":["src"]}`, EvidenceScope{Paths: []string{"."}}, nil, false},
		{"artifact is whole workspace", `{"version":1,"required_inputs":[],"artifact_paths":["."]}`, EvidenceScope{Paths: []string{"."}}, nil, false},
		{"artifact under directory", `{"version":1,"required_inputs":["src"],"artifact_paths":["src/generated-cache"]}`,
			EvidenceScope{Paths: []string{"."}}, &GraphEvidencePlan{RequiredInputs: []string{"src"}, ArtifactPaths: []string{"src/generated-cache"}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text := "Observed project facts."
			if tc.body != "" {
				text += "\n" + GraphEvidenceFence + "\n" + tc.body + "\n```"
			}
			got, err := ParseGraphEvidence(text, tc.ceiling)
			if (err == nil) != tc.ok || tc.ok && !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("graph evidence=%+v, error=%v; want=%+v, accepted=%t", got, err, tc.want, tc.ok)
			}
		})
	}
}
