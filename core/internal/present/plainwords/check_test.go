package plainwords

import (
	"slices"
	"strings"
	"testing"
)

func TestPublicWordBoundaries(t *testing.T) {
	var ids []string
	for _, term := range strings.Split(public, ",") {
		ids = append(ids, strings.ToLower(strings.TrimSpace(term)))
	}
	for _, ko := range []bool{false, true} {
		opts := Choices(ids, ko)
		for _, id := range ids {
			if len(opts[id]) == 0 {
				t.Errorf("no choice: %s", id)
			}
			for _, opt := range opts[id] {
				if !phrase.MatchString(opt) || len(matches(opt)) != 0 || persistence.MatchString(opt) {
					t.Errorf("unusable choice for %s: %q", id, opt)
				}
			}
		}
	}
	for _, tc := range []struct {
		in  string
		ids []string
	}{
		{"COMMIT, Node.js, environment variable", []string{"commit", "node.js", "environment variable"}},
		{"커밋을 커밋에서는 환경 변수부터", []string{"커밋", "환경 변수"}},
		{"커밋에서는만 커밋먼트 airport branching", nil},
		{"CLI (a place to enter instructions). API means a way for programs to talk.", nil},
		{"API. That means a way to talk.", []string{"api"}},
		{"서버는 요청에 응답하는 컴퓨터를 뜻해요.", nil},
		{"CLI, please open it.", []string{"cli"}},
		{"Don't use an API if you don't need one. Read 'server'.", []string{"api"}},
		{"`cache` /out/engine/file “server”\n> prompt", nil},
	} {
		if got := (Policy{}).IDs(tc.in); !slices.Equal(got, tc.ids) {
			t.Errorf("%q: %v; want %v", tc.in, got, tc.ids)
		}
	}
	for _, ordinary := range []string{"The store is open.", "This saves money."} {
		if (Policy{}).AboutPersistence(ordinary) {
			t.Errorf("unrelated answer classified as artifact evidence: %q", ordinary)
		}
	}
}
