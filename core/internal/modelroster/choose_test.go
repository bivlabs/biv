package modelroster

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/bivlabs/biv/core/internal/store/sqlite"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func chooseStore(t *testing.T) (*SQLStore, *sqlite.DB) {
	t.Helper()
	db := rosterDB(t, filepath.Join(t.TempDir(), "state.sqlite"))
	s, err := OpenSQL(t.Context(), db)
	storagecheck.OK(t, err)
	doc := Empty()
	doc.Providers["openai"] = []string{"gpt-6.1-sol", "gpt-6.1-mini"}
	doc.Providers["anthropic"] = []string{"claude-opus-5-5", "claude-haiku-5"}
	_, err = s.Put(t.Context(), doc)
	storagecheck.OK(t, err)
	_, err = s.SetDefault(t.Context(), &Default{Provider: "openai", Auth: "oauth", Model: "gpt-6.1-sol", Effort: "high"})
	storagecheck.OK(t, err)
	return s, db
}

func chooseCatalog(models ...string) func(context.Context) (map[string]json.RawMessage, bool) {
	return func(context.Context) (map[string]json.RawMessage, bool) {
		records := map[string]json.RawMessage{}
		for _, model := range models {
			records[model] = json.RawMessage(`{}`)
			if model == "gpt-6.1-sol" {
				records[model] = json.RawMessage(`{"input_modalities":["text","image"]}`)
			}
		}
		return records, true
	}
}

func chooseForbid(t *testing.T, db *sqlite.DB, tables ...string) {
	t.Helper()
	storagecheck.OK(t, db.Write(t.Context(), func(tx *sql.Tx) error {
		for _, table := range tables {
			for _, op := range []string{"INSERT", "UPDATE", "DELETE"} {
				if _, err := tx.Exec(`CREATE TRIGGER forbid_` + op + `_` + table + ` BEFORE ` + op + ` ON ` + table +
					` BEGIN SELECT RAISE(ABORT,'unexpected write'); END`); err != nil {
					return err
				}
			}
		}
		return nil
	}))
}

var chooseSol = Choice{Provider: "openai", Auth: "oauth", Model: "gpt-6.1-sol"}

func TestChooseFastChangesOnlyThisConversationAndReplaysTheSameAnswer(t *testing.T) {
	s, db := chooseStore(t)
	in := ChoiceInput{Ask: Ask{Profile: "fast", Scope: "conversation"}, Key: "k1", Thread: "a", Current: chooseSol,
		ClaudeOn: true, Catalog: chooseCatalog("gpt-6.1-sol", "gpt-6.1-mini")}
	got, err := s.Choose(t.Context(), in)
	if err != nil || got.Result != "changed" || got.Provider != "openai" || got.Model != "gpt-6.1-mini" ||
		got.Applies != "next_turn" || got.Facts == nil || got.Facts.Fast.Value != FactYes {
		t.Fatalf("fast = %+v %v", got, err)
	}
	if route, err := s.ConversationRoute("a"); err != nil || route == nil || *route != (Choice{Provider: "openai", Auth: "oauth", Model: "gpt-6.1-mini"}) {
		t.Fatalf("route a = %+v %v", route, err)
	}
	if route, err := s.ConversationRoute("b"); err != nil || route != nil {
		t.Fatalf("the choice leaked to b: %+v %v", route, err)
	}
	if pin, err := s.Default(); err != nil || pin == nil || pin.Model != "gpt-6.1-sol" {
		t.Fatalf("this conversation's choice moved the default: %+v %v", pin, err)
	}
	chooseForbid(t, db, "conversation_route", "roster_default", "roster_slot", "model_choice_receipt")
	if again, err := s.Choose(t.Context(), in); err != nil || !reflect.DeepEqual(again, got) {
		t.Fatalf("replay = %+v %v", again, err)
	}
	other := in
	other.Ask.Profile = "default"
	if _, err := s.Choose(t.Context(), other); !errors.Is(err, ErrChoiceConflict) {
		t.Fatalf("reused key: %v", err)
	}
}

func TestChooseSameRouteAnswersUnchangedWithoutWriting(t *testing.T) {
	s, db := chooseStore(t)
	chooseForbid(t, db, "conversation_route", "roster_default", "roster_slot")
	got, err := s.Choose(t.Context(), ChoiceInput{Ask: Ask{Model: "gpt-6.1-sol", Scope: "always"}, Key: "k", Thread: "a", Current: chooseSol})
	if err != nil || got.Result != "unchanged" || got.Model != "gpt-6.1-sol" {
		t.Fatalf("same route = %+v %v", got, err)
	}
}

func TestChooseRefusalsChangeNothing(t *testing.T) {
	s, db := chooseStore(t)
	chooseForbid(t, db, "conversation_route", "roster_default", "roster_slot")
	apiKey := Choice{Provider: "openai", Auth: "api-key", Model: "fixture"}
	for i, tc := range []struct {
		in         ChoiceInput
		reason     string
		candidates int
	}{
		{ChoiceInput{Ask: Ask{Profile: "deep", Scope: "conversation"}, Current: chooseSol}, "no_known_model", 2},
		{ChoiceInput{Ask: Ask{Model: "gpt-unknown", Scope: "always"}, Current: chooseSol, ClaudeOn: true}, "not_on_routes", 4},
		{ChoiceInput{Ask: Ask{Model: "gpt-6.1-mini", Scope: "conversation"}, Current: chooseSol, Catalog: chooseCatalog("gpt-6.1-sol")}, "not_on_routes", 1},
		{ChoiceInput{Ask: Ask{Model: "fixture", Scope: "conversation"}, Current: apiKey}, "api_key_route", 0},
		{ChoiceInput{Ask: Ask{Model: "claude-haiku-5", Scope: "conversation"}, Current: chooseSol, ClaudeOn: true, Unattended: true}, "unavailable_here", 0},
		{ChoiceInput{Ask: Ask{Profile: "deep", Scope: "conversation"}, Current: chooseSol, ClaudeOn: true, Unattended: true}, "unavailable_here", 0},
	} {
		tc.in.Key, tc.in.Thread = string(rune('a'+i)), "a"
		got, err := s.Choose(t.Context(), tc.in)
		if err != nil || got.Result != "refused" || got.Reason != tc.reason || len(got.Candidates) != tc.candidates || got.Model != "" {
			t.Fatalf("%d: %+v %v", i, got, err)
		}
	}
	if route, err := s.ConversationRoute("a"); err != nil || route != nil {
		t.Fatalf("a refusal stored a route: %+v %v", route, err)
	}
}

func TestChooseAlwaysPinsTheDefaultAndDefaultUndoesInWords(t *testing.T) {
	s, _ := chooseStore(t)
	opus := Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-opus-5-5"}
	got, err := s.Choose(t.Context(), ChoiceInput{Ask: Ask{Model: "claude-opus-5-5", Scope: "always"}, Key: "k1", Thread: "a",
		Current: chooseSol, ClaudeOn: true})
	if err != nil || got.Result != "changed" || got.Scope != "always" || got.Facts.Deep.Value != FactYes {
		t.Fatalf("always = %+v %v", got, err)
	}
	if pin, err := s.Default(); err != nil || pin == nil || Choice(*pin) != opus {
		t.Fatalf("pin = %+v %v", pin, err)
	}
	if route, err := s.ConversationRoute("a"); err != nil || route == nil || *route != opus {
		t.Fatalf("this conversation did not follow: %+v %v", route, err)
	}
	if route, err := s.ConversationRoute("b"); err != nil || route != nil {
		t.Fatalf("another conversation got a route: %+v %v", route, err)
	}
	back, err := s.Choose(t.Context(), ChoiceInput{Ask: Ask{Profile: "default", Scope: "conversation"}, Key: "k2", Thread: "a",
		Current: opus, ClaudeOn: true})
	if err != nil || back.Result != "changed" || back.Model != "claude-opus-5-5" {
		t.Fatalf("default = %+v %v", back, err)
	}
	if route, err := s.ConversationRoute("a"); err != nil || route != nil {
		t.Fatalf("back to the default kept a route: %+v %v", route, err)
	}
	vision, err := s.Choose(t.Context(), ChoiceInput{Ask: Ask{Profile: "vision", Scope: "conversation"}, Key: "k3", Thread: "c",
		Current: opus, ClaudeOn: true, Catalog: chooseCatalog("gpt-6.1-sol", "gpt-6.1-mini")})
	if err != nil || vision.Model != "gpt-6.1-sol" || vision.Facts.Vision != (Fact{Value: FactYes, Source: "catalog"}) {
		t.Fatalf("vision = %+v %v", vision, err)
	}
}
