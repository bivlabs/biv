package attachments

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestRefusalKindsKeepInvalidAndMessages(t *testing.T) {
	dir := t.TempDir()
	oversize := filepath.Join(dir, "large.png")
	if err := os.WriteFile(oversize, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(oversize, MaxInputBytes+1); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(dir, "empty.png")
	if err := os.WriteFile(empty, nil, 0600); err != nil {
		t.Fatal(err)
	}
	var frames bytes.Buffer
	palette := color.Palette{color.Black, color.White}
	if err := gif.EncodeAll(&frames, &gif.GIF{
		Image: []*image.Paletted{image.NewPaletted(image.Rect(0, 0, 4, 4), palette), image.NewPaletted(image.Rect(0, 0, 4, 4), palette)},
		Delay: []int{10, 10},
	}); err != nil {
		t.Fatal(err)
	}
	vp8x := make([]byte, 10)
	vp8x[0], vp8x[4], vp8x[7] = 0x02, 7, 5
	webp := wrapRIFFWebP(struct {
		fourCC string
		data   []byte
	}{"VP8X", vp8x}, struct {
		fourCC string
		data   []byte
	}{"ANIM", make([]byte, 6)}, struct {
		fourCC string
		data   []byte
	}{"VP8L", solidVP8L(8, 6, color.NRGBA{R: 10, G: 20, B: 30, A: 255})})

	read := func(path string) func() error {
		return func() error { _, err := Read(t.Context(), path); return err }
	}
	from := func(data []byte) func() error {
		return func() error { _, err := FromBytes(data); return err }
	}
	for _, tc := range []struct {
		name    string
		refuse  func() error
		kind    error
		message string
	}{
		{"oversize file", read(oversize), ErrTooLarge, "invalid run request: image must be a regular file at most 25 MiB"},
		{"oversize bytes", from(make([]byte, MaxInputBytes+1)), ErrTooLarge, "invalid run request: image must be a regular file at most 25 MiB"},
		{"empty file", read(empty), nil, "invalid run request: image must be a regular file at most 25 MiB"},
		{"decode bounds", from(fakePNGHeader(20000, 100)), ErrTooLarge, "invalid run request: image dimensions 20000x100 exceed safe decode limits"},
		{"animated GIF", from(frames.Bytes()), ErrAnimated, "invalid run request: animated GIF images are not supported"},
		{"animated WebP", from(webp), ErrAnimated, "invalid run request: animated WebP images are not supported"},
		{"unknown kind", from([]byte("not a picture")), nil, "invalid run request: unreadable PNG, JPEG, GIF, or WebP image"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.refuse()
			if !errors.Is(err, protocol.ErrInvalid) || err.Error() != tc.message {
				t.Fatalf("refusal = %v, want ErrInvalid with %q", err, tc.message)
			}
			for _, kind := range []error{ErrTooLarge, ErrAnimated} {
				if errors.Is(err, kind) != (kind == tc.kind) {
					t.Fatalf("errors.Is(%v, %v) = %v", err, kind, !(kind == tc.kind))
				}
			}
		})
	}
}
