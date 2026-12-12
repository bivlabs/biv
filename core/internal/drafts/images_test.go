package drafts

import (
	"reflect"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/images"
)

func TestTextOnlyEditsPreserveImagesAndExplicitRemovalIsAtomic(t *testing.T) {
	withSQLite(t, testImageEdits)
}

func testImageEdits(t *testing.T, open func() Saver) {
	store := open()
	refs := []images.Ref{{ID: strings.Repeat("a", 64), MediaType: "image/png", Bytes: 70, Width: 1, Height: 1}}
	key := Key{Workspace: "/workspace"}
	first := Change{Key: key, RequestID: "attach", Images: &refs}
	original, err := store.Put(t.Context(), first)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Put(t.Context(), Change{Key: key, RequestID: "editor", ExpectedRevision: 1, Text: "edited text"}); err != nil {
		t.Fatal(err)
	}
	got, err := store.Get(t.Context(), key)
	if err != nil || got.Revision != 2 || got.Text != "edited text" || !reflect.DeepEqual(got.Images, refs) {
		t.Fatalf("text-only edit lost attachments: %+v %v", got, err)
	}
	empty := []images.Ref{}
	if _, err := store.Put(t.Context(), Change{Key: key, RequestID: "remove", ExpectedRevision: 2, Text: got.Text, Images: &empty}); err != nil {
		t.Fatal(err)
	}
	got, err = store.Get(t.Context(), key)
	if err != nil || got.Revision != 3 || got.Text != "edited text" || got.Images == nil || len(got.Images) != 0 {
		t.Fatalf("explicit image removal changed text or missed its revision: %+v %v", got, err)
	}
	repeated, err := store.Put(t.Context(), first)
	if err != nil || repeated != original {
		t.Fatalf("old attachment receipt was not stable: %+v %v", repeated, err)
	}
	got, err = store.Get(t.Context(), key)
	if err != nil || len(got.Images) != 0 {
		t.Fatal("replaying an old receipt restored removed attachments")
	}
}
