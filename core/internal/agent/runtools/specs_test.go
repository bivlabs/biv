package runtools

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
)

func TestBriefOffersOptionalOpenChoices(t *testing.T) {
	for _, d := range LoopDefinitions(true) {
		if d.Name != "set_brief" {
			continue
		}
		var choice struct {
			Type     string
			MaxItems int
			Items    struct {
				Type      string
				MinLength int
			}
		}
		var raw struct {
			Properties map[string]json.RawMessage
			Required   []string
		}
		if err := json.Unmarshal(d.Parameters, &raw); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw.Properties["open_choices"], &choice); err != nil {
			t.Fatal(err)
		}
		if slices.Contains(raw.Required, "open_choices") || choice.Type != "array" || choice.MaxItems != 8 ||
			choice.Items.Type != "string" || choice.Items.MinLength != 1 {
			t.Fatalf("open_choices: %+v required=%v", choice, raw.Required)
		}
		return
	}
	t.Fatal("set_brief was not offered")
}

func TestBriefOffersOptionalScale(t *testing.T) {
	for _, d := range LoopDefinitions(true) {
		if d.Name != "set_brief" {
			continue
		}
		var raw struct {
			Properties map[string]struct {
				Type string
				Enum []string
			}
			Required []string
		}
		if err := json.Unmarshal(d.Parameters, &raw); err != nil {
			t.Fatal(err)
		}
		scale, ok := raw.Properties["scale"]
		if !ok || slices.Contains(raw.Required, "scale") || scale.Type != "string" ||
			!slices.Equal(scale.Enum, []string{"small_change", "feature", "new_product"}) {
			t.Fatalf("scale: %+v offered=%v required=%v", scale, ok, raw.Required)
		}
		return
	}
	t.Fatal("set_brief was not offered")
}

func TestBriefOffersOptionalAlternatives(t *testing.T) {
	type node struct {
		Type                 string
		Enum                 []string
		MinItems, MaxItems   int
		MinLength, MaxLength int
		Required             []string
		AdditionalProperties *bool
		Properties           map[string]node
		Items                *node
	}
	for _, d := range LoopDefinitions(true) {
		if d.Name != "set_brief" {
			continue
		}
		var raw node
		if err := json.Unmarshal(d.Parameters, &raw); err != nil {
			t.Fatal(err)
		}
		ways, ok := raw.Properties["alternatives"]
		if !ok || slices.Contains(raw.Required, "alternatives") {
			t.Fatalf("alternatives offered=%v required=%v", ok, raw.Required)
		}
		options := ways.Properties["options"]
		if ways.Type != "object" || ways.AdditionalProperties == nil || *ways.AdditionalProperties ||
			!slices.Equal(ways.Required, []string{"options", "recommended", "why", "by"}) ||
			!slices.Equal(ways.Properties["by"].Enum, []string{"biv", "person"}) || ways.Properties["why"].MaxLength != 160 ||
			options.MinItems != 2 || options.MaxItems != 3 || options.Items == nil ||
			!slices.Equal(options.Items.Required, []string{"id", "approach", "trade_off"}) ||
			options.Items.Properties["approach"].MaxLength != 80 || options.Items.Properties["trade_off"].MaxLength != 120 {
			t.Fatalf("alternatives shape: %+v", ways)
		}
		return
	}
	t.Fatal("set_brief was not offered")
}

func TestBriefOffersOptionalStudy(t *testing.T) {
	type node struct {
		Type                 string
		MinItems, MaxItems   int
		MinLength, MaxLength int
		Pattern              string
		Required             []string
		AdditionalProperties *bool
		Properties           map[string]node
		Items                *node
	}
	for _, d := range LoopDefinitions(true) {
		if d.Name != "set_brief" {
			continue
		}
		var raw node
		if err := json.Unmarshal(d.Parameters, &raw); err != nil {
			t.Fatal(err)
		}
		study, ok := raw.Properties["study"]
		if !ok || slices.Contains(raw.Required, "study") {
			t.Fatalf("study offered=%v required=%v", ok, raw.Required)
		}
		cases, refs, design := study.Properties["cases"], study.Properties["references"], study.Properties["design"]
		closed := func(n node) bool {
			return n.Type == "object" && n.AdditionalProperties != nil && !*n.AdditionalProperties
		}
		if !closed(study) || !slices.Equal(study.Required, []string{"cases", "design", "references"}) ||
			cases.MinItems != 1 || cases.MaxItems != 6 || refs.MinItems != 1 || refs.MaxItems != 12 ||
			cases.Items == nil || refs.Items == nil || !closed(*cases.Items) || !closed(*refs.Items) || !closed(design) ||
			!slices.Equal(cases.Items.Required, []string{"name", "takeaway", "source"}) ||
			!slices.Equal(refs.Items.Required, []string{"title", "url"}) || !slices.Equal(design.Required, []string{"choice", "why"}) {
			t.Fatalf("study shape: %+v", study)
		}
		rejected := design.Properties["rejected"]
		for _, tc := range []struct {
			name string
			n    node
			max  int
		}{
			{"name", cases.Items.Properties["name"], 80}, {"takeaway", cases.Items.Properties["takeaway"], 240},
			{"source", cases.Items.Properties["source"], 2048}, {"choice", design.Properties["choice"], 240},
			{"why", design.Properties["why"], 400}, {"title", refs.Items.Properties["title"], 160},
			{"url", refs.Items.Properties["url"], 2048},
		} {
			if tc.n.Type != "string" || tc.n.MinLength != 1 || tc.n.MaxLength != tc.max {
				t.Errorf("%s: %+v", tc.name, tc.n)
			}
		}
		if rejected.Type != "array" || rejected.MaxItems != 3 || rejected.Items == nil || rejected.Items.MaxLength != 160 ||
			refs.Items.Properties["url"].Pattern != "^https?://" || refs.Items.Properties["date"].Pattern != "^[0-9]{4}-[0-9]{2}-[0-9]{2}$" {
			t.Fatalf("rejected %+v url %+v date %+v", rejected, refs.Items.Properties["url"], refs.Items.Properties["date"])
		}
		departs := cases.Items.Properties["departs"]
		what, why := departs.Properties["what"], departs.Properties["why"]
		if !closed(departs) || slices.Contains(cases.Items.Required, "departs") || !slices.Equal(departs.Required, []string{"what", "why"}) ||
			what.Type != "string" || what.MinLength != 1 || what.MaxLength != 80 || why.Type != "string" || why.MinLength != 1 || why.MaxLength != 160 {
			t.Fatalf("departs %+v", departs)
		}
		return
	}
	t.Fatal("set_brief was not offered")
}

func TestRuntimeTargetsDoNotGrantActions(t *testing.T) {
	fact := tools.Assessment{}
	v := View{Research: Family{Definitions: []provider.Tool{{Name: "read_source"}}}, Assess: func(context.Context, provider.ToolCall) tools.Assessment { return fact }}
	specs := Specs(func(v View) View { return v })
	for _, tc := range []struct {
		name, mode, args string
		effect           registry.Effects
	}{
		{"browser_open", "local", `{"path":"index.html"}`, registry.Read},
		{"browser_open", "fresh", `{"url":"https://example.com"}`, registry.Outbound},
		{"browser_open", "local", `{"url":"https://example.com"}`, 0},
		{"browser_open", "dev", `{"url":"http://localhost:8080/"}`, 0},
		{"browser_open", "local", `{"url":"https://example.com","path":"index.html"}`, 0},
		{"observe_html", "local", `{"path":"site.html"}`, registry.Read},
		{"search_web", "search", `{"query":"syntax"}`, registry.Outbound},
		{"read_page", "profile", `{"mode":"profile","url":"https://example.com"}`, registry.Outbound},
		{"read_page", "fresh", `{"mode":"profile","url":"https://example.com"}`, 0},
		{"read_source", "", `{"url":"https://example.com"}`, registry.Outbound},
		{"read_source", "", `{"url":"https://127.0.0.1"}`, 0},
		{"browser_act", "dev", `{"action":"click"}`, 0},
	} {
		v.AllowsMode = func(mode string) bool { return mode == tc.mode }
		found := false
		for _, s := range specs {
			if s.Name != tc.name {
				continue
			}
			found = true
			call := provider.ToolCall{Name: tc.name, Arguments: json.RawMessage(tc.args)}
			a := s.Assess(t.Context(), v, call)
			if a.Effects != tc.effect || a.Facts.Danger() != nil {
				t.Fatalf("%s %s: effects=%v danger=%v", tc.name, tc.args, a.Effects, a.Facts.Danger())
			}
		}
		if !found {
			t.Fatal(tc.name)
		}
	}
	for _, s := range specs {
		op, offered := s.Factory(View{})
		if offered {
			t.Fatalf("empty projection offered %s", s.Name)
		}
		if s.Name == "ask_user" || s.Name == "read_command_output" {
			continue
		}
		if op.RequireGrant == nil || !errors.Is(op.RequireGrant(), tools.ErrArguments) {
			t.Fatalf("missing grant check for %s", s.Name)
		}
		if _, err := op.Run(t.Context(), provider.ToolCall{Name: s.Name}); !errors.Is(err, tools.ErrArguments) {
			t.Fatalf("unoffered %s: %v", s.Name, err)
		}
	}
}
