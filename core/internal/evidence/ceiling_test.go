package evidence

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
)

func TestCeilingWireIdentities(t *testing.T) {
	for _, tc := range []struct {
		flag, templateHash, planHash string
		paths                        []string
	}{
		{"", "98e236e0defb2681c4446fa5109294ce25ac64350e894a43073bd1104c8ab874", "fa1be083d8791ce812d2afb994885042024702abd0ef77d1f0ba3d2bf5d20942", []string{"docs/ideas.md", "pkg/dep", "pkg/tool"}},
		{`,"anchor_ceiling":false`, "98e236e0defb2681c4446fa5109294ce25ac64350e894a43073bd1104c8ab874", "fa1be083d8791ce812d2afb994885042024702abd0ef77d1f0ba3d2bf5d20942", []string{"docs/ideas.md", "pkg/dep", "pkg/tool"}},
		{`,"anchor_ceiling":true`, "92c7aa8c5f8560a1ea007313bec69167d44bd0213eebf3e129ba1212579748ab", "c6a26d6afacddb32ad3602023fb4ec06a2cb4ffc7c43fdce6ab3915af6decb25", []string{"docs", "docs/ideas.md", "pkg", "pkg/dep", "pkg/tool"}},
	} {
		var template Scope
		if err := json.Unmarshal([]byte(`{"paths":["pkg","docs","pkg"],"graph_plan":{"required_inputs":["pkg/dep"],"artifact_paths":["pkg/cache"]`+tc.flag+`}}`), &template); err != nil {
			t.Fatal(err)
		}
		scope, err := Resolve(template, []string{"pkg/tool", "pkg/dep"}, []string{"docs/ideas.md"}, false)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(scope)
		if err != nil || !slices.Equal(scope.Paths, tc.paths) || scope.TemplateSHA256 != tc.templateHash || digest(raw) != tc.planHash {
			t.Errorf("flag %q: scope %s, hash %s, error %v", tc.flag, raw, digest(raw), err)
		}
	}
}

func TestCeilingCannotMaskGraphDeclarations(t *testing.T) {
	template := Scope{Paths: []string{"pkg"}, GraphPlan: &GraphPlan{
		RequiredInputs: []string{"pkg/dep"}, ArtifactPaths: []string{"pkg/cache"}, AnchorCeiling: true}}
	for _, tc := range []struct{ input, write string }{
		{"outside", "pkg/doc"}, {"pkg/dep", "outside"}, {"pkg/CACHE/input", "pkg/doc"}, {"pkg/dep", "pkg/cache/doc"}, {"pkg/dep", "pkg"},
	} {
		if _, err := Resolve(template, []string{tc.input}, []string{tc.write}, false); !errors.Is(err, ErrScope) {
			t.Errorf("admitted input %q, write %q: %v", tc.input, tc.write, err)
		}
	}
	for _, a := range []string{"elsewhere", "pkg/dep"} {
		template.GraphPlan.ArtifactPaths = []string{a}
		if _, err := Resolve(template, nil, nil, false); !errors.Is(err, ErrScope) {
			t.Errorf("admitted artifact %q: %v", a, err)
		}
	}
}

func TestCeilingBaselineRetainsDeclaredWorkAheadOfUnrelatedRoots(t *testing.T) {
	ws, store := t.TempDir(), t.TempDir()
	template := Scope{Paths: []string{"."}, GraphPlan: &GraphPlan{RequiredInputs: []string{"z-input"}, AnchorCeiling: true}}
	for i := range MaxTotalBytes / MaxFileBytes {
		name := fmt.Sprintf("a-hog-%d", i)
		template.Paths = append(template.Paths, name)
		put(t, ws, name, bytes.Repeat([]byte("x"), MaxFileBytes))
	}
	for i := range MaxEntries + 1 {
		put(t, ws, fmt.Sprintf("noise/%03d", i), nil)
	}
	for _, name := range []string{"z-input", "z-graph/dep", "z-writes/ideas.md"} {
		put(t, ws, name, []byte(name))
	}
	scope, err := Resolve(template, []string{"z-graph"}, []string{"z-writes"}, false)
	if err != nil {
		t.Fatal(err)
	}
	o, err := CaptureStored(t.Context(), ws, scope, true, store, "z-graph", "z-writes")
	if err != nil || !o.Complete || o.Manifest.Count != 268 || len(o.Entries) != MaxEntries {
		t.Fatalf("incorrect inventory: %+v, %d rows, %v %v", o.Manifest, len(o.Entries), o.Problems, err)
	}
	for _, name := range []string{"z-input", "z-graph/dep", "z-writes/ideas.md"} {
		e := indexEntries(o)[name]
		if e.ContentState != "retained" || string(e.Content) != name || e.SHA256 != digest([]byte(name)) {
			t.Errorf("%s: lost retained bytes/detail: state %q content %q", name, e.ContentState, e.Content)
		}
	}
}
