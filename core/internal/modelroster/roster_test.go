package modelroster_test

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func document(openai, anthropic []string) modelroster.Document {
	return modelroster.Document{Version: 1, Providers: map[string][]string{"openai": openai, "anthropic": anthropic}}
}

func TestRosterPersistsOrderAcrossReopen(t *testing.T) {
	directory := t.TempDir()
	store, err := modelroster.OpenSQL(t.Context(), storagecheck.ProfileDB(t, directory))
	if err != nil {
		t.Fatal(err)
	}
	empty, err := store.Get()
	if err != nil || !reflect.DeepEqual(empty, document([]string{}, []string{})) {
		t.Fatalf("new roster: %+v %v", empty, err)
	}
	want := document([]string{"gpt-6.1-sol", "gpt-6-luna"}, []string{"claude-opus-5-5"})
	if _, err := store.Put(t.Context(), want); err != nil {
		t.Fatal(err)
	}
	reopened, err := modelroster.OpenSQL(t.Context(), storagecheck.ProfileDB(t, directory))
	if err != nil {
		t.Fatal(err)
	}
	got, err := reopened.Get()
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("roster lost across restart: %+v %v", got, err)
	}
	models, err := reopened.Models("openai")
	if err != nil || !reflect.DeepEqual(models, want.Providers["openai"]) {
		t.Fatalf("provider roster: %v %v", models, err)
	}
	if models, err := reopened.Models("other"); err != nil || len(models) != 0 || models == nil {
		t.Fatalf("unknown provider roster: %#v %v", models, err)
	}
}

func TestRosterPutIsIdempotentAndFillsAbsentProviders(t *testing.T) {
	directory := t.TempDir()
	store, err := modelroster.OpenSQL(t.Context(), storagecheck.ProfileDB(t, directory))
	if err != nil {
		t.Fatal(err)
	}
	input := modelroster.Document{Version: 1, Providers: map[string][]string{"openai": {"a", "b"}}}
	first, err := store.Put(t.Context(), input)
	if err != nil || !reflect.DeepEqual(first, document([]string{"a", "b"}, []string{})) {
		t.Fatalf("first put: %+v %v", first, err)
	}
	db := storagecheck.ProfileDB(t, directory)
	storagecheck.OK(t, db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`CREATE TRIGGER no_rewrite BEFORE DELETE ON roster_model BEGIN SELECT RAISE(ABORT,'unnecessary rewrite'); END`)
		return err
	}))
	second, err := store.Put(t.Context(), input)
	if err != nil || !reflect.DeepEqual(first, second) {
		t.Fatalf("repeated put: %+v %v", second, err)
	}

}

func TestRosterRejectsInvalidDocumentsWithoutChange(t *testing.T) {
	store, err := modelroster.OpenSQL(t.Context(), storagecheck.ProfileDB(t, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	kept := document([]string{"kept"}, []string{})
	if _, err := store.Put(t.Context(), kept); err != nil {
		t.Fatal(err)
	}
	many := make([]string, modelroster.MaxModels+1)
	for i := range many {
		many[i] = "model-" + strings.Repeat("x", i+1)
	}
	for name, input := range map[string]modelroster.Document{
		"version":      {Version: 2, Providers: map[string][]string{}},
		"no providers": {Version: 1},
		"provider":     {Version: 1, Providers: map[string][]string{"gemini": {"x"}}},
		"empty id":     document([]string{""}, nil),
		"long id":      document([]string{strings.Repeat("m", modelroster.MaxModelBytes+1)}, nil),
		"space":        document([]string{"gpt 6"}, nil),
		"control":      document([]string{"gpt\n6"}, nil),
		"utf8":         document([]string{"\xff"}, nil),
		"duplicate":    document([]string{"a", "a"}, nil),
		"too many":     document(many, nil),
	} {
		if _, err := store.Put(t.Context(), input); !errors.Is(err, modelroster.ErrInvalid) {
			t.Fatalf("%s accepted: %v", name, err)
		}
	}
	boundary := document(append([]string{strings.Repeat("m", modelroster.MaxModelBytes)}, many[:modelroster.MaxModels-1]...), nil)
	if _, err := store.Put(t.Context(), boundary); err != nil {
		t.Fatalf("limits are inclusive: %v", err)
	}
	if got, err := store.Get(); err != nil || len(got.Providers["openai"]) != modelroster.MaxModels {
		t.Fatalf("boundary roster: %+v %v", got, err)
	}
}

func TestRosterFailsClosedWhenInitializedStateDisappears(t *testing.T) {
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "models-roster.initialized"), []byte("models-roster-v1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(directory, "models-roster")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := modelroster.ReadLegacy(filepath.Join(directory, "models-roster")); !errors.Is(err, modelroster.ErrConfiguration) {
		t.Fatalf("lost roster was silently recreated: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(directory, "models-roster")); !os.IsNotExist(err) {
		t.Fatalf("open repaired missing roster: %v", err)
	}
}
