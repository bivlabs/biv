package runtools

import (
	"errors"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/tools"
)

func TestSaveNameKeptRule(t *testing.T) {
	for _, tc := range []struct {
		in, want SaveNameArgs
		ok       bool
	}{
		{SaveNameArgs{Name: "  before   the redesign "}, SaveNameArgs{"before the redesign", SaveBefore}, true},
		{SaveNameArgs{Name: "v1", At: SaveAfter}, SaveNameArgs{"v1", SaveAfter}, true},
		{SaveNameArgs{Name: "리디자인 전", At: SaveBefore}, SaveNameArgs{"리디자인 전", SaveBefore}, true},
		{SaveNameArgs{Name: strings.Repeat("가", 60)}, SaveNameArgs{strings.Repeat("가", 60), SaveBefore}, true},
		{SaveNameArgs{Name: " " + strings.Repeat("a", 60) + "\u00a0"}, SaveNameArgs{strings.Repeat("a", 60), SaveBefore}, true},
		{SaveNameArgs{Name: strings.Repeat("가", 61)}, SaveNameArgs{}, false},
		{SaveNameArgs{Name: "   "}, SaveNameArgs{}, false},
		{SaveNameArgs{}, SaveNameArgs{}, false},
		{SaveNameArgs{Name: "before\nthe"}, SaveNameArgs{}, false},
		{SaveNameArgs{Name: "a\tb"}, SaveNameArgs{}, false},
		{SaveNameArgs{Name: "a\x00b"}, SaveNameArgs{}, false},
		{SaveNameArgs{Name: "\xff"}, SaveNameArgs{}, false},
		{SaveNameArgs{Name: "fine", At: "later"}, SaveNameArgs{}, false},
	} {
		got, err := tc.in.Kept()
		if tc.ok != (err == nil) || got != tc.want {
			t.Fatalf("%q at %q: got %+v, %v", tc.in.Name, tc.in.At, got, err)
		}
		if err != nil && !errors.Is(err, tools.ErrArguments) {
			t.Fatalf("%q: error kind %v", tc.in.Name, err)
		}
	}
}

func TestSameSaveNameIgnoresCaseOnly(t *testing.T) {
	if !SameSaveName("Before The Redesign", "before the redesign") || !SameSaveName("리디자인 전", "리디자인 전") ||
		SameSaveName("v1", "v2") || SameSaveName("before the redesign", "beforethe redesign") {
		t.Fatal("wrong name comparison")
	}
}
