package selection

import (
	"errors"
	"slices"
	"testing"
)

func TestExistingSelection(t *testing.T) {
	got, err := ParseSelection(" 3,1,3 ")
	if err != nil || !slices.Equal(got, []int{3, 1}) {
		t.Fatalf("single selections changed: %v %v", got, err)
	}
	if _, err := ParseSelection("17"); !errors.Is(err, ErrSelection) {
		t.Fatalf("upper bound was lost: %v", err)
	}
}
