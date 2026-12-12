package service_test

import (
	"errors"
	"testing"

	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/statefixture"
)

func TestLanguagePersistsOnlyValidChoicesAndWaitsForAdmission(t *testing.T) {
	ctx := t.Context()
	store := statefixture.Stores(t, t.TempDir()).Roster
	lang, err := service.OpenLanguage(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	if err := lang.Set(ctx, "fr"); err == nil {
		t.Fatal("accepted an unsupported language")
	}
	if err := lang.Set(ctx, "en"); err != nil {
		t.Fatal(err)
	}
	refusal := errors.New("refused admission")
	if err := lang.Admit(ctx, func(string) error { return refusal }); !errors.Is(err, refusal) {
		t.Fatal(err)
	}
	if got, err := lang.Current(ctx); got != "" || err != nil {
		t.Fatalf("failed admission published the pending choice: %q %v", got, err)
	}
	if err := store.SeedLanguage(ctx, "ko"); err != nil {
		t.Fatal(err)
	}
	reopened, err := service.OpenLanguage(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := reopened.Current(ctx); got != "en" || err != nil {
		t.Fatalf("explicit English lost across reopen: %q %v", got, err)
	}
}
