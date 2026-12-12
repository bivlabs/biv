package modelroster_test

import (
	"database/sql"
	"errors"
	"reflect"
	"testing"

	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func TestPinnedDefaultPersistsBesideTheRosterAndRefusesAPIKeyRoutes(t *testing.T) {
	directory := t.TempDir()
	db := storagecheck.ProfileDB(t, directory)
	store, err := modelroster.OpenSQL(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	if pinned, err := store.Default(); err != nil || pinned != nil {
		t.Fatalf("a new store has a pinned default: %+v %v", pinned, err)
	}
	roster := document([]string{"gpt-6.1-sol"}, []string{"claude-opus-5-5"})
	if _, err := store.Put(t.Context(), roster); err != nil {
		t.Fatal(err)
	}
	want := modelroster.Default{Provider: "anthropic", Auth: "oauth", Model: "not-in-the-roster", Effort: "medium"}
	if got, err := store.SetDefault(t.Context(), &want); err != nil || got == nil || *got != want {
		t.Fatalf("set: %+v %v", got, err)
	}
	exec := func(q string) {
		t.Helper()
		storagecheck.OK(t, db.Write(t.Context(), func(tx *sql.Tx) error { _, err := tx.Exec(q); return err }))
	}
	exec(`CREATE TRIGGER unchanged_default BEFORE INSERT ON roster_default BEGIN SELECT RAISE(ABORT,'unexpected replacement'); END`)
	if _, err := store.SetDefault(t.Context(), &want); err != nil {
		t.Fatal(err)
	}
	exec(`DROP TRIGGER unchanged_default`)
	for _, refused := range []modelroster.Default{
		{Provider: "anthropic", Auth: "api-key", Model: "claude-opus-5-5"},
		{Provider: "gemini", Auth: "oauth", Model: "x"},
		{Provider: "openai", Auth: "oauth", Model: "two words"},
		{Provider: "openai", Auth: "oauth", Model: "gpt-6.1-sol", Effort: "High"},
	} {
		_, err := store.SetDefault(t.Context(), &refused)
		if !errors.Is(err, modelroster.ErrInvalidDefault) || errors.Is(err, modelroster.ErrSubscriptionOnly) != (refused.Auth == "api-key") {
			t.Fatalf("%+v: %v", refused, err)
		}
	}
	reopened, err := modelroster.OpenSQL(t.Context(), storagecheck.ProfileDB(t, directory))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := reopened.Default(); err != nil || got == nil || *got != want {
		t.Fatalf("pinned default lost across restart or changed by a refused value: %+v %v", got, err)
	}
	if got, err := reopened.Get(); err != nil || !reflect.DeepEqual(got, roster) {
		t.Fatalf("the roster changed: %+v %v", got, err)
	}
	if got, err := reopened.SetDefault(t.Context(), nil); err != nil || got != nil {
		t.Fatalf("clear: %+v %v", got, err)
	}
	if got, err := reopened.Default(); err != nil || got != nil {
		t.Fatalf("cleared default is still pinned: %+v %v", got, err)
	}
	exec(`INSERT INTO roster_default VALUES(1,'openai','api-key','x','')`)
	if _, err := reopened.Default(); !errors.Is(err, modelroster.ErrConfiguration) {
		t.Fatalf("an invalid stored default was served: %v", err)
	}
	if _, err := reopened.SetDefault(t.Context(), &want); !errors.Is(err, modelroster.ErrConfiguration) {
		t.Fatalf("an invalid stored default was silently overwritten: %v", err)
	}
}
