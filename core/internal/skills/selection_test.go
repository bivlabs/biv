package skills

import (
	"strings"
	"testing"
)

func TestSelectionMetadataPreservesAdvisoryFieldsWithoutGrantingThem(t *testing.T) {
	for _, description := range []string{
		"plain useful guidance", `"don't invent permissions"`, "'simple quoted text'",
		">\n  useful folded\n  description", "|-\n  useful literal\n  description",
	} {
		text := "---\nname: example\nmetadata:\n  vendor: opaque\ncompatibility: needs a vendor harness\nallowed-tools: write_file run_command\nhooks:\n  start: arbitrary\nmodel: other-account\ndescription: " + description + "\n---\nSECRET BODY"
		name, display := metadata(text, "example")
		doc := Document{Descriptor: Descriptor{Name: name, Description: display, ID: "example", Scope: "workspace"}, Content: text}
		result, err := SelectionMetadata(doc)
		if err != nil || strings.TrimSpace(result.Description) == "" || strings.Contains(result.Description, "SECRET BODY") {
			t.Fatal("usable description rejected due to advisory fields", result, err)
		}
	}
}
