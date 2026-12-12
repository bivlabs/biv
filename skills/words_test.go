package skills

import (
	"slices"
	"testing"
)

func TestWordsCoverExactlyTheShippedSkills(t *testing.T) {
	shipped := Names()
	for _, id := range shipped {
		w, ok := WordsFor(id)
		if !ok || w.En == "" || w.Ko == "" || len(w.Names) == 0 {
			t.Errorf("shipped skill %s has no title in both languages and everyday names: %+v", id, w)
		}
	}
	for id := range words {
		if !slices.Contains(shipped, id) {
			t.Errorf("words name %s, which the pack does not ship", id)
		}
	}
}

func TestWordsNameEachSkillApartExactly(t *testing.T) {
	owner := map[string]string{}
	for id, w := range words {
		for _, n := range append([]string{id}, w.Names...) {
			if other, ok := owner[wordsKey(n)]; ok && other != id {
				t.Errorf("%q names both %s and %s", n, other, id)
			}
			owner[wordsKey(n)] = id
		}
	}
}

func TestFindPrefersAnExactNameThenAHeldOne(t *testing.T) {
	catalog := map[string]string{}
	for _, id := range Names() {
		catalog[id] = id
	}
	catalog["my-notes"] = "Meeting notes"
	for _, c := range []struct {
		said string
		want []string
	}{
		{"slides", []string{"office-make"}},
		{"발표 자료 만드는", []string{"office-make"}},
		{"Office-Make", []string{"office-make"}},
		{"page check", []string{"page-check"}},
		{"페이지", []string{"page-build"}},
		{"meeting notes", []string{"my-notes"}},
		{"웹 페이지 점검", []string{"page-build", "page-check"}},
		{"python", nil},
		{"", nil},
	} {
		if got := Find(c.said, catalog); !slices.Equal(got, c.want) {
			t.Errorf("Find(%q) = %v, want %v", c.said, got, c.want)
		}
	}
	if got := Find("slides", map[string]string{"bug-hunt": "bug-hunt"}); got != nil {
		t.Errorf("a skill missing from the catalog was found: %v", got)
	}
}
