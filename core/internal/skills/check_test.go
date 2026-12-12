package skills

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestCheckReportsDeclarationsUnsupportedFormatsAndExactHashChanges(t *testing.T) {
	workspace, user := canonicalDirectory(t), t.TempDir()
	catalog := Catalog{UserRoot: user, everyFolder: true}
	marker := filepath.Join(t.TempDir(), "must-not-exist")
	content := "---\nname: example\ndescription: >-\n  first\n  second\ncompatibility: Requires imaginary-tool\nallowed-tools: Read Bash(git:*)\ncontext: fork\nmcp:\n  command: ignored\ncustom: true\nmetadata:\n  label: ignored\n---\n!`touch " + marker + "`\n"
	seed(t, user, "example", content)
	seed(t, user, "legacy", "legacy raw markdown")
	if err := os.WriteFile(filepath.Join(user, "README.md"), []byte("excluded"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(user, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	selected := []Ref{{Scope: "user", ID: "example", SHA256: digest(content)},
		{Scope: "workspace", ID: "missing", SHA256: digest("missing")}}
	report, err := catalog.Check(t.Context(), workspace, "user", selected)
	if err != nil || report.ObservedAt.IsZero() || report.Workspace != workspace || len(report.Entries) != 2 ||
		len(report.Roots) != 1 || len(report.Excluded) != 2 || report.SelectionChecks[0].Status != "match" || report.SelectionChecks[1].Status != "missing" {
		t.Fatalf("diagnostics: %+v %v", report, err)
	}
	entry := report.Entries[0]
	if !entry.Descriptor.Available || entry.Descriptor.SHA256 != digest(content) || entry.Compatibility != "Requires imaginary-tool" ||
		!reflect.DeepEqual(entry.DeclaredTools, []string{"Read", "Bash(git:*)"}) {
		t.Fatalf("advisory declaration parsing: %+v", entry)
	}
	codes := map[string]bool{}
	for _, finding := range entry.Findings {
		codes[finding.Code] = true
	}
	for _, code := range []string{"harness_field", "unsupported_format", "unsupported_field", "advisory_tools", "advisory_compatibility"} {
		if !codes[code] {
			t.Fatalf("missing finding %s: %+v", code, entry.Findings)
		}
	}
	document, err := catalog.Get(t.Context(), workspace, "user", "example")
	if err != nil || document.Content != content {
		t.Fatalf("raw body changed: %+v %v", document, err)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("skill text executed: %v", err)
	}
	seed(t, user, "example", "changed body")
	changed, err := catalog.Check(t.Context(), workspace, "user", selected)
	if err != nil || changed.SelectionChecks[0].Status != "changed" ||
		changed.SelectionChecks[0].ExpectedSHA256 != digest(content) || changed.SelectionChecks[0].ObservedSHA256 != digest("changed body") {
		t.Fatalf("hash diagnostic: %+v %v", changed, err)
	}
	if err := os.Remove(filepath.Join(user, "example", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	missing, err := catalog.Check(t.Context(), workspace, "user", selected)
	if err != nil || missing.SelectionChecks[0].Status != "missing" || missing.SelectionChecks[0].ObservedSHA256 != "" {
		t.Fatalf("missing selected entry: %+v %v", missing, err)
	}
}

func TestCheckReportsRootLimitsAndBoundsExclusions(t *testing.T) {
	workspace, user := canonicalDirectory(t), t.TempDir()
	for i := 0; i < 256; i++ {
		if err := os.WriteFile(filepath.Join(user, strings.Repeat("x", 81)+fmt.Sprintf("%03d", i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	catalog := Catalog{UserRoot: user, everyFolder: true}
	report, err := catalog.Check(t.Context(), workspace, "user", nil)
	if err != nil || len(report.Excluded) != 256 || report.ExcludedTruncated || !report.Roots[0].Accessible {
		t.Fatalf("excluded entries: %d %+v %v", len(report.Excluded), report.Roots, err)
	}
	local := filepath.Join(workspace, ".agents", "skills")
	if err := os.MkdirAll(local, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(local, "README.md"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	all, err := catalog.Check(t.Context(), workspace, "all", nil)
	if err != nil || len(all.Excluded) != 256 || !all.ExcludedTruncated {
		t.Fatalf("exclusion bound: %+v %v", all, err)
	}
	if err := os.WriteFile(filepath.Join(user, "overflow"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	report, err = catalog.Check(t.Context(), workspace, "user", nil)
	if err != nil || report.Roots[0].Accessible || !strings.Contains(report.Roots[0].Problem, "256") || len(report.Entries) != 0 {
		t.Fatalf("root overflow: %+v %v", report, err)
	}
	if _, err := catalog.List(t.Context(), workspace, "user"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ordinary list silently truncated root: %v", err)
	}
}

func TestCheckKeepsInvalidOrUnsupportedMetadataAdvisory(t *testing.T) {
	for _, test := range []struct {
		name, body, code, field, displayName string
	}{
		{"missing description", "---\nname: example\n---\nbody", "missing_field", "description", ""},
		{"duplicate field", "---\nname: example\nname: other\ndescription: text\n---", "invalid_field", "name", ""},
		{"invalid name", "---\nname: UPPER\ndescription: text\n---", "invalid_field", "name", ""},
		{"tool sequence", "---\nname: example\ndescription: text\nallowed-tools: [Read, Bash]\n---", "unsupported_format", "allowed-tools", ""},
		{"unclosed header", "---\nname: example\ndescription: text", "unsupported_format", "", ""},
		{"long header", "---\n" + strings.Repeat("# comment\n", 257) + "---", "unsupported_format", "", ""},
		{"empty double quoted name", "---\r\nname: \"\"\r\ndescription: text\r\n---\r\nbody", "missing_field", "name", "example"},
		{"empty single quoted name", "---\nname: ''\ndescription: text\n---\nbody", "missing_field", "name", "example"},
		{"blank quoted name", "---\nname: '   '\ndescription: text\n---\nbody", "invalid_field", "name", "example"},
	} {
		t.Run(test.name, func(t *testing.T) {
			catalog := Catalog{UserRoot: t.TempDir()}
			seed(t, catalog.UserRoot, "example", test.body)
			workspace := canonicalDirectory(t)
			report, err := catalog.Check(t.Context(), workspace, "user", nil)
			if err != nil || len(report.Entries) != 1 || !report.Entries[0].Descriptor.Available ||
				report.Entries[0].Descriptor.SHA256 != digest(test.body) ||
				strings.TrimSpace(report.Entries[0].Descriptor.Name) == "" ||
				test.displayName != "" && report.Entries[0].Descriptor.Name != test.displayName {
				t.Fatalf("advisory metadata blocked raw Markdown: %+v %v", report, err)
			}
			document, err := catalog.Get(t.Context(), workspace, "user", "example")
			if err != nil || document.Content != test.body || document.SHA256 != digest(test.body) {
				t.Fatalf("display metadata changed original content: %+v %v", document, err)
			}
			found := false
			for _, finding := range report.Entries[0].Findings {
				found = found || finding.Code == test.code && finding.Field == test.field
			}
			if !found {
				t.Fatalf("missing %s/%s: %+v", test.code, test.field, report.Entries[0].Findings)
			}
			if test.field == "allowed-tools" && len(report.Entries[0].DeclaredTools) != 0 {
				t.Fatal("unsupported tool syntax was interpreted")
			}
		})
	}
}
