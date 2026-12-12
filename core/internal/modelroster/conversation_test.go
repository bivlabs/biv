package modelroster

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"path/filepath"
	"reflect"
	"testing"
	"testing/fstest"

	"github.com/bivlabs/biv/core/internal/store/sqlite"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func conversationReaders(t *testing.T, s *SQLStore) map[string]any {
	t.Helper()
	ctx := t.Context()
	doc, err := s.Get()
	storagecheck.OK(t, err)
	models, err := s.Models("openai")
	storagecheck.OK(t, err)
	pin, err := s.Default()
	storagecheck.OK(t, err)
	slots, err := s.Slots()
	storagecheck.OK(t, err)
	_, _, err = s.Slot("work")
	storagecheck.OK(t, err)
	sel, err := s.Selection(ctx)
	storagecheck.OK(t, err)
	language, err := s.Language(ctx)
	storagecheck.OK(t, err)
	return map[string]any{"roster": doc, "models": models, "default": pin, "slots": slots, "selection": sel, "language": language}
}

func TestConversationRoutesMigrateFreshAndFromTodaysSchema(t *testing.T) {
	ctx := t.Context()
	fresh, err := OpenSQL(ctx, rosterDB(t, filepath.Join(t.TempDir(), "state.sqlite")))
	storagecheck.OK(t, err)
	if route, err := fresh.ConversationRoute("thread"); err != nil || route != nil {
		t.Fatalf("fresh store route = %+v %v", route, err)
	}

	path := filepath.Join(t.TempDir(), "state.sqlite")
	db := rosterDB(t, path)
	today := fstest.MapFS{}
	for _, name := range []string{"0001_roster.sql", "0002_language.sql", "0003_selections.sql", "0004_language_requests.sql"} {
		body, err := fs.ReadFile(migrations, name)
		storagecheck.OK(t, err)
		today[name] = &fstest.MapFile{Data: body}
	}
	storagecheck.OK(t, sqlite.MigrateSet(ctx, db, "modelroster", today))
	storagecheck.OK(t, db.Write(ctx, func(tx *sql.Tx) error {
		for _, q := range []string{
			`UPDATE roster_provider SET model_count=1 WHERE provider='openai'`,
			`INSERT INTO roster_model VALUES('openai',0,'gpt-6.1-sol')`,
			`INSERT INTO roster_default VALUES(1,'openai','oauth','gpt-6.1-sol','high')`,
			`INSERT INTO roster_slot VALUES(0,'work','openai','oauth','gpt-6.1-sol','','','','','',20,3)`,
			`INSERT INTO user_language VALUES(1,'ko')`,
			`INSERT INTO language_request VALUES('k','ko')`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		return nil
	}))
	storagecheck.OK(t, db.Close())
	upgraded, err := OpenSQL(ctx, rosterDB(t, path))
	storagecheck.OK(t, err)
	before := conversationReaders(t, upgraded)
	if pin := before["default"].(*Default); pin == nil || pin.Model != "gpt-6.1-sol" || before["language"] != "ko" {
		t.Fatalf("upgrade lost today's state: %+v", before)
	}
	if route, err := upgraded.ConversationRoute("thread"); err != nil || route != nil {
		t.Fatalf("upgraded store route = %+v %v", route, err)
	}
	result, err := upgraded.Choose(ctx, ChoiceInput{Ask: Ask{Model: "gpt-6.1-sol", Scope: "conversation"}, Key: "k1", Thread: "thread",
		Current: Choice{Provider: "openai", Auth: "api-key", Model: "fixture"}})
	if err != nil || result.Result != "changed" {
		t.Fatalf("choice on the upgraded store: %+v %v", result, err)
	}
	reopened, err := OpenSQL(ctx, rosterDB(t, path))
	storagecheck.OK(t, err)
	if after := conversationReaders(t, reopened); !reflect.DeepEqual(after, before) {
		t.Fatalf("readers changed after a conversation route: %+v != %+v", after, before)
	}
	want := Choice{Provider: "openai", Auth: "oauth", Model: "gpt-6.1-sol"}
	if route, err := reopened.ConversationRoute("thread"); err != nil || route == nil || *route != want {
		t.Fatalf("route across reopen = %+v %v", route, err)
	}
}

func TestConversationRouteRefusesAPIKeyRoutes(t *testing.T) {
	ctx := t.Context()
	db := rosterDB(t, filepath.Join(t.TempDir(), "state.sqlite"))
	s, err := OpenSQL(ctx, db)
	storagecheck.OK(t, err)
	write := func(f func(context.Context, *sql.Tx) error) error {
		return db.Write(ctx, func(tx *sql.Tx) error { return f(ctx, tx) })
	}
	err = write(func(ctx context.Context, tx *sql.Tx) error {
		return setConversationRoute(ctx, tx, "thread", Choice{Provider: "openai", Auth: "api-key", Model: "fixture"})
	})
	if !errors.Is(err, ErrSubscriptionOnly) {
		t.Fatalf("API-key route stored: %v", err)
	}
	err = write(func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO conversation_route VALUES('thread','openai','api-key','fixture','')`)
		return err
	})
	if err == nil {
		t.Fatal("the table took an API-key route")
	}
	if route, err := s.ConversationRoute("thread"); err != nil || route != nil {
		t.Fatalf("route = %+v %v", route, err)
	}
}
