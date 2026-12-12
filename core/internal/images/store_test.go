package images

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixture(t *testing.T, format string) []byte {
	t.Helper()
	picture := image.NewNRGBA(image.Rect(0, 0, 3, 2))
	picture.Set(1, 1, color.NRGBA{R: 200, G: 80, B: 30, A: 255})
	var out bytes.Buffer
	var err error
	if format == "png" {
		err = png.Encode(&out, picture)
	} else {
		err = jpeg.Encode(&out, picture, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestImageObjectsSurviveReopenAndIdenticalRetry(t *testing.T) {
	for _, format := range []string{"png", "jpeg"} {
		t.Run(format, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "images")
			store, err := Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			data := fixture(t, format)
			ref, err := store.Put(t.Context(), "shot."+format, data)
			if err != nil {
				t.Fatal(err)
			}
			reopened, err := Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			info, got, err := reopened.Get(t.Context(), ref.ID)
			if err != nil || !bytes.Equal(got, data) || info.Width != 3 || info.Height != 2 ||
				info.MediaType != "image/"+format {
				t.Fatalf("reopened image: %+v %v", info, err)
			}
			retry, err := reopened.Put(t.Context(), ref.Name, data)
			if err != nil || retry != ref {
				t.Fatalf("identical retry: %+v %v", retry, err)
			}
		})
	}
}

func TestImageInputRejectsIncompleteAndOversizedData(t *testing.T) {
	pngData := fixture(t, "png")
	for _, data := range [][]byte{nil, []byte("not an image"), pngData[:33], make([]byte, MaxBytes+1)} {
		if _, err := Inspect(data); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted invalid image of %d bytes: %v", len(data), err)
		}
	}
	ref, err := Inspect(pngData)
	if err != nil {
		t.Fatal(err)
	}
	ref.Width, ref.Height = MaxDimension, MaxDimension
	if err := ref.Validate(); !errors.Is(err, ErrInvalid) {
		t.Fatal("accepted an oversized pixel allocation")
	}
	ref.Width, ref.Height, ref.Bytes = 3, 2, MaxBytes
	if err := ValidateSelection([]Ref{ref, ref, ref}); !errors.Is(err, ErrInvalid) {
		t.Fatal("accepted an oversized image context")
	}
}

func TestStoredImageCorruptionIsNotSilentlyReplaced(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "images")
	store, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	data := fixture(t, "png")
	ref, err := store.Put(t.Context(), "photo.png", data)
	if err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatalf("stored image files: %v %v", files, err)
	}
	if err := os.WriteFile(filepath.Join(dir, files[0].Name()), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Get(t.Context(), ref.ID); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("corrupt image was served: %v", err)
	}
	if _, err := store.Put(t.Context(), ref.Name, data); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("retry silently repaired the stored object: %v", err)
	}
	if _, _, err := store.Get(t.Context(), "../outside"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("accepted an image path: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := store.Get(ctx, strings.Repeat("0", 64)); !errors.Is(err, context.Canceled) {
		t.Fatalf("ignored cancellation: %v", err)
	}
}
