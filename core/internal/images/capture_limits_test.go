package images

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestCaptureRefLimits(t *testing.T) {
	const sixMiB = 6 << 20
	for _, tc := range []struct {
		name                 string
		width, height, bytes int
		wantErr              error
	}{
		{"at byte, width and pixel limits", 8000, 2500, sixMiB, nil},
		{"at height limit", 2500, 8000, 1, nil},
		{"one byte over", 1, 1, sixMiB + 1, ErrInvalid},
		{"one column over", 8001, 1, 1, ErrInvalid},
		{"one row over", 1, 8001, 1, ErrInvalid},
		{"over pixel limit within both axes", 8000, 2501, 1, ErrInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ref := Ref{ID: strings.Repeat("a", 64), MediaType: "image/png", Bytes: tc.bytes, Width: tc.width, Height: tc.height}
			if err := ref.Validate(); !errors.Is(err, tc.wantErr) {
				t.Fatalf("%dx%d, %d bytes: got %v, want %v", tc.width, tc.height, tc.bytes, err, tc.wantErr)
			}
		})
	}
}

func TestCaptureSelectionLimits(t *testing.T) {
	const twoMiB = 2 << 20
	for _, tc := range []struct {
		name                     string
		count, bytes, extraBytes int
		wantErr                  error
	}{
		{"eight images at sixteen MiB", 8, twoMiB, 0, nil},
		{"one byte over sixteen MiB", 8, twoMiB, 1, ErrInvalid},
		{"nine small images", 9, 1, 0, ErrInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			refs := make([]Ref, tc.count)
			for i := range refs {
				refs[i] = Ref{ID: fmt.Sprintf("%064x", i), MediaType: "image/png", Width: 1, Height: 1, Bytes: tc.bytes}
			}
			refs[len(refs)-1].Bytes += tc.extraBytes
			if err := ValidateSelection(refs); !errors.Is(err, tc.wantErr) {
				t.Fatalf("selection: got %v, want %v", err, tc.wantErr)
			}
		})
	}
}
