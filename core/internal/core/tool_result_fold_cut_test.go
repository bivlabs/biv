package core

import "testing"

func TestFoldCutKeepsWholeLinesAndCharacters(t *testing.T) {
	for _, test := range []struct {
		name, content string
		limit, cut    int
	}{
		{"whole lines", "ab\ncd\nef", 7, 6},
		{"a line longer than the limit", "abcdef", 4, 4},
		{"a Korean character across the limit", "가나다", 7, 6},
		{"an invalid byte", "ab\xffcd\n", 6, 2},
		{"exactly the limit", "ab\n", 3, 3},
	} {
		if cut := foldCut(test.content, test.limit); cut != test.cut {
			t.Errorf("%s: cut at %d, want %d", test.name, cut, test.cut)
		}
	}
}

func TestCommonFoldSizeFitsTheTurnAboveTheFloor(t *testing.T) {
	for _, test := range []struct {
		name        string
		sizes       []int
		turn, share int
	}{
		{"already fits", []int{100, 200}, 300, -1},
		{"the smaller stay whole", []int{60_000, 10_000, 60_000, 10_000}, 100_000, 40_000},
		{"never below the floor", []int{100_000, 100_000, 100_000}, 3_000, 2 << 10},
	} {
		if share := commonFoldSize(test.sizes, test.turn); share != test.share {
			t.Errorf("%s: common size %d, want %d", test.name, share, test.share)
		}
	}
}
