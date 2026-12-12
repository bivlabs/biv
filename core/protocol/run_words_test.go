package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestValidRunWords(t *testing.T) {
	for _, tc := range []struct {
		words string
		want  bool
	}{
		{"nightly-build", true},
		{"weekly report", true},
		{strings.Repeat("이", 120), true},
		{"", false},
		{strings.Repeat("x", 121), false},
		{" lead", false},
		{"trail ", false},
		{"two\nlines", false},
		{"tab\tinside", false},
		{"bell\a", false},
		{"bad\xff", false},
	} {
		if got := ValidRunWords(tc.words); got != tc.want {
			t.Errorf("ValidRunWords(%q) = %v, want %v", tc.words, got, tc.want)
		}
	}
}

func TestRunWordsAbsentBytes(t *testing.T) {
	for _, tc := range []struct {
		value any
		want  string
	}{
		{TurnOptions{SkillsOff: []string{"pack/a"}}, `{"skills_off":["pack/a"]}`},
		{ThreadListParams{Workspace: "/w", Limit: 2}, `{"workspace":"/w","limit":2}`},
		{Thread{ID: "t", Workspace: "/w", Turns: 1}, `{"id":"t","workspace":"/w","turns":1,"created_at":"0001-01-01T00:00:00Z","updated_at":"0001-01-01T00:00:00Z"}`},
		{TurnStartParams{RequestKey: "k", Thread: "t", Text: "x"}, `{"request_key":"k","thread":"t","text":"x"}`},
		{TurnOptions{Name: "n", Origin: "cron"}, `{"name":"n","origin":"cron"}`},
		{ThreadListParams{Name: "n", Origin: "cron"}, `{"name":"n","origin":"cron"}`},
	} {
		data, err := json.Marshal(tc.value)
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != tc.want {
			t.Errorf("%T: got %s, want %s", tc.value, data, tc.want)
		}
	}
}
