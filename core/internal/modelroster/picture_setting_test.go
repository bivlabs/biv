package modelroster

import (
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/bivlabs/biv/core/internal/store/sqlite"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func TestPictureSettingStartsOffAndSurvivesReopen(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db := storagecheck.ProfileDB(t, dir)
	older := fstest.MapFS{}
	names, err := fs.Glob(migrations, "000[1-7]_*.sql")
	storagecheck.OK(t, err)
	if len(names) != 7 {
		t.Fatalf("older migrations %v", names)
	}
	for _, name := range names {
		data, err := fs.ReadFile(migrations, name)
		storagecheck.OK(t, err)
		older[name] = &fstest.MapFile{Data: data}
	}
	storagecheck.OK(t, sqlite.MigrateSet(ctx, db, "modelroster", older))
	s, err := OpenSQL(ctx, db)
	storagecheck.OK(t, err)
	storagecheck.OK(t, s.SetLanguage(ctx, "ko"))
	local, err := s.PicturesLocal(ctx)
	if err != nil || local {
		t.Fatalf("older store: %v %v", local, err)
	}
	storagecheck.OK(t, s.SetPicturesLocal(ctx, true))
	reopened, err := OpenSQL(ctx, storagecheck.ProfileDB(t, dir))
	storagecheck.OK(t, err)
	if local, err := reopened.PicturesLocal(ctx); err != nil || !local {
		t.Fatalf("after reopen: %v %v", local, err)
	}
	storagecheck.OK(t, reopened.SetPicturesLocal(ctx, false))
	if local, err := reopened.PicturesLocal(ctx); err != nil || local {
		t.Fatalf("after off: %v %v", local, err)
	}
}
