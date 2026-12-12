package skills

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestEachPackSkillReadsAsTheEngineReadsIt(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var folders []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		folders = append(folders, e.Name())
		t.Run(e.Name(), func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join(e.Name(), "SKILL.md"))
			if err != nil {
				t.Fatal(err)
			}
			fields, err := frontmatter(string(data))
			if err != nil {
				t.Fatal(err)
			}
			if fields["name"] != e.Name() {
				t.Errorf("name %q, want its folder %q", fields["name"], e.Name())
			}
			if n := utf8.RuneCountInString(fields["description"]); n == 0 || n > 1024 {
				t.Errorf("the description has %d characters, want 1 to 1024", n)
			}
		})
	}
	want := []string{"backend-build", "bug-hunt", "case-study", "code-cleanup", "code-craft", "data-answer", "design-research", "git-ops", "idea-shape", "natural-writing",
		"office-make", "page-build", "page-check", "page-polish", "quality-check", "report-page", "security-audit", "source-guide", "system-design", "web-launch"}
	if got := strings.Join(folders, " "); got != strings.Join(want, " ") {
		t.Errorf("pack folders %q, want %q", got, strings.Join(want, " "))
	}
}

func frontmatter(text string) (map[string]string, error) {
	lines := strings.Split(text, "\n")
	if strings.TrimRight(lines[0], "\r") != "---" {
		return nil, errors.New("no header: the first line is not ---")
	}
	fields := map[string]string{}
	for i, l := range lines[1:] {
		if i == 256 {
			break
		}
		l = strings.TrimRight(l, "\r")
		if l == "---" {
			return fields, nil
		}
		key, value, ok := strings.Cut(l, ":")
		if !ok || key == "" || strings.TrimSpace(key) != key {
			return nil, fmt.Errorf("line %d is not a key on its own line: %q", i+2, l)
		}
		if _, seen := fields[key]; seen {
			return nil, fmt.Errorf("%s appears twice", key)
		}
		value = strings.TrimSpace(value)
		switch {
		case value == "" || strings.HasPrefix(value, ">") || strings.HasPrefix(value, "|"):
			return nil, fmt.Errorf("%s does not fit on its line", key)
		case strings.HasPrefix(value, `"`):
			inner, closed := strings.CutSuffix(value[1:], `"`)
			if !closed || strings.ContainsAny(inner, `"\`) {
				return nil, fmt.Errorf("%s is not a simple quoted string", key)
			}
			value = inner
		}
		fields[key] = value
	}
	return nil, errors.New("the header does not close within 256 lines")
}
