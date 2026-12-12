package modelroster

import (
	"context"
	"database/sql"
	"encoding/json"
	"io/fs"
	"path/filepath"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/bivlabs/biv/core/internal/store/sqlite"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func TestResolveEffortPicksOnlyALevelTheModelOffers(t *testing.T) {
	offered := []string{"high", "low", "turbo"}
	for _, tc := range []struct {
		intent string
		known  bool
		want   string
	}{
		{"highest", true, "high"}, {"lowest", true, "low"}, {"low", true, "low"}, {"turbo", true, "turbo"},
		{"xhigh", true, "base"}, {"default", true, "base"}, {"", true, "base"}, {"highest", false, "base"},
	} {
		if got := ResolveEffort(tc.intent, "base", offered, tc.known); got != tc.want {
			t.Fatalf("%q known=%t resolved to %q, want %q", tc.intent, tc.known, got, tc.want)
		}
	}
	if got := ResolveEffort("highest", "base", []string{"turbo"}, true); got != "base" {
		t.Fatalf("a level outside the rank was picked as the highest: %q", got)
	}
}

func effortOffers(models map[string][]string, asked *[]string) func(context.Context, string, string) ([]string, bool) {
	return func(_ context.Context, provider, model string) ([]string, bool) {
		*asked = append(*asked, provider+"/"+model)
		efforts, ok := models[model]
		return efforts, ok
	}
}

func effortChoose(t *testing.T, s *SQLStore, key, thread, effort, scope string, efforts func(context.Context, string, string) ([]string, bool)) ChoiceResult {
	t.Helper()
	got, err := s.Choose(t.Context(), ChoiceInput{Ask: Ask{Effort: effort, Scope: scope}, Key: key, Thread: thread, Current: chooseSol, Efforts: efforts})
	storagecheck.OK(t, err)
	return got
}

func effortIntentOf(t *testing.T, s *SQLStore, thread string) string {
	t.Helper()
	intent, err := s.EffortIntent(thread)
	storagecheck.OK(t, err)
	return intent
}

func TestChooseEffortKeepsAnIntentAndNeverAModel(t *testing.T) {
	s, _ := chooseStore(t)
	var asked []string
	offers := effortOffers(map[string][]string{"gpt-6.1-sol": {"low", "high"}}, &asked)
	pin, err := s.Default()
	storagecheck.OK(t, err)

	first := effortChoose(t, s, "k1", "a", "highest", "conversation", offers)
	if first.Result != "changed" || first.Effort != "high" || first.Model != "gpt-6.1-sol" || effortIntentOf(t, s, "a") != "highest" || effortIntentOf(t, s, "b") != "" {
		t.Fatalf("harder = %+v", first)
	}
	if replay := effortChoose(t, s, "k1", "a", "highest", "conversation", offers); replay.Result != first.Result || replay.Effort != first.Effort {
		t.Fatalf("replay = %+v", replay)
	}
	if got := effortChoose(t, s, "k2", "a", "highest", "conversation", offers); got.Result != "unchanged" {
		t.Fatalf("the same effort again = %+v", got)
	}
	if got := effortChoose(t, s, "k3", "a", "lowest", "conversation", offers); got.Result != "changed" || got.Effort != "low" || effortIntentOf(t, s, "a") != "lowest" {
		t.Fatalf("quicker = %+v", got)
	}
	if got := effortChoose(t, s, "k4", "a", "highest", "always", offers); got.Result != "changed" || effortIntentOf(t, s, "a") != "highest" || effortIntentOf(t, s, "b") != "highest" {
		t.Fatalf("harder from now on = %+v", got)
	}
	if got := effortChoose(t, s, "k5", "a", "default", "conversation", offers); got.Result != "changed" || effortIntentOf(t, s, "a") != "" || effortIntentOf(t, s, "b") != "highest" {
		t.Fatalf("normal for this conversation = %+v", got)
	}
	if got := effortChoose(t, s, "k6", "b", "default", "always", offers); got.Result != "changed" || effortIntentOf(t, s, "a") != "" || effortIntentOf(t, s, "b") != "" {
		t.Fatalf("normal from now on = %+v", got)
	}
	if got := effortChoose(t, s, "k7", "b", "default", "always", offers); got.Result != "unchanged" {
		t.Fatalf("normal again = %+v", got)
	}
	after, err := s.Default()
	storagecheck.OK(t, err)
	for _, thread := range []string{"a", "b"} {
		if route, err := s.ConversationRoute(thread); err != nil || route != nil {
			t.Fatalf("an effort stored a route for %s: %+v %v", thread, route, err)
		}
	}
	if *after != *pin || slices.ContainsFunc(asked, func(m string) bool { return m != "openai/gpt-6.1-sol" }) {
		t.Fatalf("pin %+v -> %+v; efforts asked of %v", pin, after, asked)
	}
}

func TestChooseEffortChecksTheModelTheConversationChose(t *testing.T) {
	s, _ := chooseStore(t)
	_, err := s.Choose(t.Context(), ChoiceInput{Ask: Ask{Model: "gpt-6.1-mini", Scope: "conversation"}, Key: "model", Thread: "a", Current: chooseSol})
	storagecheck.OK(t, err)
	var asked []string
	got := effortChoose(t, s, "effort", "a", "highest", "conversation", effortOffers(map[string][]string{"gpt-6.1-mini": {"medium"}}, &asked))
	route, err := s.ConversationRoute("a")
	storagecheck.OK(t, err)
	if got.Effort != "medium" || got.Model != "gpt-6.1-mini" || !slices.Equal(asked, []string{"openai/gpt-6.1-mini"}) || route == nil || route.Model != "gpt-6.1-mini" || route.Effort != "" {
		t.Fatalf("effort on the chosen model = %+v asked %v route %+v", got, asked, route)
	}
}

func TestChooseEffortRefusalsChangeNothing(t *testing.T) {
	s, db := chooseStore(t)
	chooseForbid(t, db, "conversation_effort", "default_effort", "conversation_route", "roster_default", "roster_slot")
	var asked []string
	offers := effortOffers(map[string][]string{"gpt-6.1-sol": {"low", "high"}}, &asked)
	for _, tc := range []struct {
		effort  string
		current Choice
		efforts func(context.Context, string, string) ([]string, bool)
		reason  string
		listed  []string
	}{
		{"medium", chooseSol, offers, "effort_not_offered", []string{"low", "high"}},
		{"highest", Choice{Provider: "openai", Auth: "oauth", Model: "gpt-6.1-mini"}, offers, "efforts_unknown", nil},
		{"highest", chooseSol, nil, "efforts_unknown", nil},
		{"highest", Choice{Provider: "openai", Auth: "api-key", Model: "fixture"}, offers, "api_key_route", nil},
	} {
		got, err := s.Choose(t.Context(), ChoiceInput{Ask: Ask{Effort: tc.effort, Scope: "always"}, Key: tc.reason + tc.effort + tc.current.Model,
			Thread: "a", Current: tc.current, Efforts: tc.efforts})
		if err != nil || got.Result != "refused" || got.Reason != tc.reason || !slices.Equal(got.Efforts, tc.listed) {
			t.Fatalf("%s on %s = %+v %v", tc.effort, tc.current.Model, got, err)
		}
	}
	if intent := effortIntentOf(t, s, "a"); intent != "" {
		t.Fatalf("a refusal stored %q", intent)
	}
}

func TestAModelAskKeepsItsReceiptDigest(t *testing.T) {
	raw, err := json.Marshal(Ask{Model: "gpt-6.1-sol", Scope: "conversation"})
	if err != nil || string(raw) != `{"model":"gpt-6.1-sol","scope":"conversation"}` {
		t.Fatalf("%s %v", raw, err)
	}
}

func TestEffortIntentsMigrateFromTheConversationRouteSchema(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	db := rosterDB(t, path)
	before := fstest.MapFS{}
	for _, name := range []string{"0001_roster.sql", "0002_language.sql", "0003_selections.sql", "0004_language_requests.sql", "0005_conversation_routes.sql"} {
		body, err := fs.ReadFile(migrations, name)
		storagecheck.OK(t, err)
		before[name] = &fstest.MapFile{Data: body}
	}
	storagecheck.OK(t, sqlite.MigrateSet(ctx, db, "modelroster", before))
	storagecheck.OK(t, db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO conversation_route VALUES('a','openai','oauth','gpt-6.1-sol','high')`)
		return err
	}))
	storagecheck.OK(t, db.Close())
	upgraded, err := OpenSQL(ctx, rosterDB(t, path))
	storagecheck.OK(t, err)
	route, err := upgraded.ConversationRoute("a")
	storagecheck.OK(t, err)
	if route == nil || route.Effort != "high" || effortIntentOf(t, upgraded, "a") != "" {
		t.Fatalf("upgraded route %+v", route)
	}
	var version int
	storagecheck.OK(t, upgraded.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT max(version) FROM schema_migrations_modelroster`).Scan(&version)
	}))
	newest, err := fs.Glob(migrations, "[0-9]*.sql")
	storagecheck.OK(t, err)
	if version != len(newest) {
		t.Fatalf("migrated to version %d of %d", version, len(newest))
	}
}
