package service

import (
	"testing"

	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func TestPicturesLocalPublishesEachChangeAndSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	store, err := modelroster.OpenSQL(t.Context(), storagecheck.ProfileDB(t, dir))
	storagecheck.OK(t, err)
	l, err := OpenPicturesLocal(t.Context(), store)
	storagecheck.OK(t, err)
	var published []bool
	l.OnChanged(func(local bool) error { published = append(published, local); return nil })
	if l.On() {
		t.Fatal("on before any words")
	}
	storagecheck.OK(t, l.Set(t.Context(), true))
	storagecheck.OK(t, l.Set(t.Context(), true))
	if !l.On() || len(published) != 1 || !published[0] {
		t.Fatalf("on=%t published %v", l.On(), published)
	}
	reopened, err := modelroster.OpenSQL(t.Context(), storagecheck.ProfileDB(t, dir))
	storagecheck.OK(t, err)
	restarted, err := OpenPicturesLocal(t.Context(), reopened)
	storagecheck.OK(t, err)
	if !restarted.On() {
		t.Fatal("the setting did not survive a restart")
	}
	storagecheck.OK(t, restarted.Set(t.Context(), false))
	if restarted.On() {
		t.Fatal("still on after off")
	}
}
