package runtools

import (
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/tools/registry"
)

func TestWebReadingClassifiesEveryBuiltinOutboundTool(t *testing.T) {
	acting := []string{"browser_open", "show_in_browser", "browser_handoff", "browser_signins"}
	var outbound []string
	for _, spec := range Specs(func(struct{}) View { return View{} }) {
		if spec.Effects&registry.Outbound == 0 {
			continue
		}
		outbound = append(outbound, spec.Name)
		if slices.Contains(WebReading, spec.Name) && (spec.Effects != registry.Outbound || spec.Source.Kind != registry.Builtin) {
			t.Fatalf("%s reads the web but declares %v from %+v", spec.Name, spec.Effects, spec.Source)
		}
	}
	want := append(slices.Clone(WebReading), acting...)
	slices.Sort(outbound)
	slices.Sort(want)
	if !slices.Equal(outbound, want) {
		t.Fatalf("built-in Outbound tools %v, classified %v", outbound, want)
	}
}

func TestRunRecordsAreBuiltinWriteOnly(t *testing.T) {
	found := map[string]bool{}
	for _, spec := range Specs(func(struct{}) View { return View{} }) {
		if slices.Contains(RunRecords, spec.Name) {
			if spec.Effects != registry.Write || spec.Opaque || spec.Source.Kind != registry.Builtin {
				t.Fatalf("%s declares %v, opaque %t, from %+v", spec.Name, spec.Effects, spec.Opaque, spec.Source)
			}
			found[spec.Name] = true
		}
	}
	if len(found) != len(RunRecords) {
		t.Fatalf("run records %v, specs found %v", RunRecords, found)
	}
}
