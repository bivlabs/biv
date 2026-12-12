package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestDevPagesAndQAToolsAreForBuildRunsWithExecOnly(t *testing.T) {
	policy := &browser.Policy{Caller: "fixture", Modes: []string{"fresh", "dev"}, MaxReads: 4, Priority: "background"}
	qa := []string{"browser_act", "browser_console", "browser_baseline", "browser_layout", "browser_contrast", "browser_motion"}
	names := func(request Request) []string {
		var out []string
		for _, tool := range browserDefinitions(request) {
			out = append(out, tool.Name)
		}
		return out
	}
	build := Request{Mode: "work", AllowExec: true, Browser: policy}
	for _, name := range qa {
		if !slices.Contains(names(build), name) {
			t.Fatalf("a Work run with exec lacks %s: %v", name, names(build))
		}
	}
	for label, request := range map[string]Request{
		"plan":            {Mode: "plan", Browser: policy},
		"build_read_only": {Mode: "work", Browser: policy},
	} {
		for _, name := range qa {
			if slices.Contains(names(request), name) {
				t.Fatalf("a %s run was offered %s", label, name)
			}
		}
		tools := runTools{run: Run{ID: "run-1", Request: request}}
		open := provider.ToolCall{ID: "open", Name: "browser_open", Arguments: json.RawMessage(`{"url":"http://127.0.0.1:5173/"}`)}
		if _, err := tools.browserPage(t.Context(), open); !errors.Is(err, ErrInvalid) {
			t.Fatalf("a %s run opened a dev server: %v", label, err)
		}
		for _, name := range qa {
			call := provider.ToolCall{ID: name, Name: name, Arguments: json.RawMessage(`{}`)}
			if _, err := tools.browserPage(t.Context(), call); !errors.Is(err, ErrInvalid) {
				t.Fatalf("a %s run ran %s: %v", label, name, err)
			}
		}
	}
}

func TestBrowserCheckRecordsNameTheElementsTheirFindingsReportByRef(t *testing.T) {
	first, second := &browser.Target{Role: "region", Name: "First"}, &browser.Target{Role: "region", Name: "Second"}
	layout := browser.LayoutReport{
		Overlaps: []browser.LayoutIssue{{Kind: "overlap", Ref: "s2e1", Target: first, OtherRef: "s2e2", OtherTarget: second}},
		Clipped:  []browser.LayoutIssue{{Kind: "clipped", Element: "div.box"}},
	}
	got := layoutItems(layout)
	want := []BrowserCheckItem{{Kind: "overlap", Ref: "s2e1", Target: first, OtherRef: "s2e2", Other: second}}
	if !slices.EqualFunc(got, want, func(a, b BrowserCheckItem) bool {
		return a.Kind == b.Kind && a.Ref == b.Ref && a.OtherRef == b.OtherRef && *a.Target == *b.Target && *a.Other == *b.Other
	}) {
		t.Fatalf("layout items %+v, want %+v", got, want)
	}
	button := &browser.Target{Role: "button", Name: "Add one"}
	contrast := browser.ContrastReport{
		Failing:      []browser.ContrastFinding{{Element: "p"}, {Element: "button", Ref: "s2e3", Target: button}},
		Undetermined: []browser.ContrastFinding{{Element: "h1", Ref: "s2e4"}},
	}
	items := contrastItems(contrast)
	if len(items) != 2 || items[0].Kind != "failing" || items[0].Ref != "s2e3" || items[0].Target != button ||
		items[1].Kind != "undetermined" || items[1].Target != nil {
		t.Fatalf("contrast items %+v", items)
	}
	data, err := json.Marshal(layout)
	if err != nil || bytes.Contains(data, []byte("region")) {
		t.Fatalf("the model-facing report carries record-only names: %s %v", data, err)
	}
}

func TestOnlyTheNewestThreeResultImagesGoWithAModelCall(t *testing.T) {
	store, err := images.Open(filepath.Join(t.TempDir(), "images"))
	if err != nil {
		t.Fatal(err)
	}
	e := &Engine{Images: store}
	refs := make([]images.Ref, 5)
	for i := range refs {
		var data bytes.Buffer
		if err := png.Encode(&data, image.NewGray(image.Rect(0, 0, i+1, 1))); err != nil {
			t.Fatal(err)
		}
		if refs[i], err = store.Put(t.Context(), "shot.png", data.Bytes()); err != nil {
			t.Fatal(err)
		}
	}
	user := map[string][]byte{"user-image": {1}}
	input := provider.Input{ImageData: user, Messages: []provider.Message{
		{Role: provider.ToolRole, ToolCallID: "a", ResultImages: refs[:2]},
		{Role: provider.User, Content: "next"},
		{Role: provider.ToolRole, ToolCallID: "b", ResultImages: refs[2:4]},
		{Role: provider.ToolRole, ToolCallID: "c", ResultImages: refs[4:]},
	}}
	data, err := e.withResultImages(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	for i, ref := range refs {
		_, attached := data[ref.ID]
		if attached != (i >= 2) {
			t.Errorf("image %d attached=%t, want only the newest three", i, attached)
		}
	}
	if len(data) != 4 || len(user) != 1 || data["user-image"] == nil {
		t.Fatalf("the request's own images changed: %d entries, caller map %d", len(data), len(user))
	}
	input.Messages[3].ResultImages[0].Width++
	if _, err := e.withResultImages(t.Context(), input); err == nil {
		t.Fatal("a result image whose metadata differs from its bytes was attached")
	}
}
