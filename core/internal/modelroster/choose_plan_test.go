package modelroster

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/bivlabs/biv/core/internal/store/sqlite"
	"github.com/bivlabs/biv/core/internal/testdata/slotsfixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func choosePlanStore(t *testing.T) (*SQLStore, *sqlite.DB) {
	t.Helper()
	db := rosterDB(t, filepath.Join(t.TempDir(), "state.sqlite"))
	s, err := OpenSQL(t.Context(), db)
	storagecheck.OK(t, err)
	var slots []Slot
	storagecheck.OK(t, json.Unmarshal([]byte(slotsfixture.Recommended), &slots))
	_, err = s.SetSlots(t.Context(), slots)
	storagecheck.OK(t, err)
	return s, db
}

var (
	choosePlanSol    = Choice{Provider: "openai", Auth: "oauth", Model: "gpt-6.2-sol", Effort: "xhigh"}
	choosePlanSonnet = Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-sonnet-5-6", Effort: "xhigh"}
	choosePlanAstra  = Choice{Provider: "openai", Auth: "oauth", Model: "gpt-6.3-astra", Effort: "xhigh"}
	choosePlanOpus   = Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-opus-5-6"}
)

func TestChoosePlanFromTheRecommendedSlotsWithAnEmptyRoster(t *testing.T) {
	s, _ := choosePlanStore(t)
	for i, tc := range []struct {
		ask     Ask
		slot    string
		current Choice
		want    Choice
	}{
		{Ask{Plan: PlanClaude}, "", choosePlanSol, choosePlanSonnet},
		{Ask{Plan: PlanOther}, "", choosePlanSol, choosePlanSonnet},
		{Ask{Plan: PlanChatGPT}, "", choosePlanSonnet, choosePlanSol},
		{Ask{Plan: PlanOther}, "", choosePlanSonnet, choosePlanSol},
		{Ask{Plan: PlanClaude}, "plan", choosePlanAstra, Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-opus-5-6", Effort: "xhigh"}},
		{Ask{Model: "claude-opus-5-6"}, "", choosePlanSol, choosePlanOpus},
		{Ask{Profile: "deep"}, "", choosePlanSol, choosePlanOpus},
	} {
		tc.ask.Scope = "conversation"
		thread := string(rune('a' + i))
		got, err := s.Choose(t.Context(), ChoiceInput{Ask: tc.ask, Key: thread, Thread: thread, Current: tc.current, Slot: tc.slot, ClaudeOn: true})
		if err != nil || got.Result != "changed" || got.Provider != tc.want.Provider || got.Model != tc.want.Model {
			t.Fatalf("%d: %+v %v", i, got, err)
		}
		if route, err := s.ConversationRoute(thread); err != nil || route == nil || *route != tc.want {
			t.Fatalf("%d: route = %+v %v", i, route, err)
		}
	}
	if doc, err := s.Get(); err != nil || !reflect.DeepEqual(doc, Empty()) {
		t.Fatalf("a choice wrote the roster: %+v %v", doc, err)
	}
}

func TestChoosePlanRefusalsWriteNothing(t *testing.T) {
	s, db := choosePlanStore(t)
	chooseForbid(t, db, "conversation_route", "roster_default", "roster_slot")
	var asked []Choice
	var stops []int
	open := func(reason string) func(context.Context, Choice, int) (string, error) {
		return func(_ context.Context, route Choice, stopAt int) (string, error) {
			asked, stops = append(asked, route), append(stops, stopAt)
			return reason, nil
		}
	}
	never := func(context.Context, Choice, int) (string, error) {
		t.Fatal("Claude's sign-in was checked for a choice that cannot move to it")
		return "", nil
	}
	claude := Ask{Plan: PlanClaude, Scope: "conversation"}
	for i, tc := range []struct {
		in       ChoiceInput
		result   string
		reason   string
		provider string
	}{
		{ChoiceInput{Ask: claude, Current: choosePlanSol, ClaudeOpen: never}, "refused", ChoiceSignInNeeded, "anthropic"},
		{ChoiceInput{Ask: Ask{Model: "claude-opus-5-6", Scope: "conversation"}, Current: choosePlanSol, ClaudeOpen: never}, "refused", ChoiceSignInNeeded, "anthropic"},
		{ChoiceInput{Ask: claude, Current: choosePlanSol, ClaudeOn: true, ClaudeOpen: open(ChoiceSignInNeeded)}, "refused", ChoiceSignInNeeded, "anthropic"},
		{ChoiceInput{Ask: claude, Current: choosePlanSol, ClaudeOn: true, ClaudeOpen: open(ChoicePlanStopped)}, "refused", ChoicePlanStopped, "anthropic"},
		{ChoiceInput{Ask: claude, Current: choosePlanSol, ClaudeOn: true, Unattended: true, ClaudeOpen: never}, "refused", "unavailable_here", ""},
		{ChoiceInput{Ask: Ask{Plan: PlanChatGPT, Scope: "conversation"}, Current: choosePlanSonnet, ClaudeOn: true, Catalog: chooseCatalog()}, "refused", "not_on_routes", ""},
		{ChoiceInput{Ask: claude, Current: choosePlanSonnet, ClaudeOn: true, ClaudeOpen: never}, "unchanged", "", "anthropic"},
		{ChoiceInput{Ask: claude, Current: choosePlanOpus, ClaudeOn: true, ClaudeOpen: never}, "unchanged", "", "anthropic"},
	} {
		tc.in.Key, tc.in.Thread = string(rune('a'+i)), "a"
		got, err := s.Choose(t.Context(), tc.in)
		if err != nil || got.Result != tc.result || got.Reason != tc.reason || got.Provider != tc.provider {
			t.Fatalf("%d: %+v %v", i, got, err)
		}
	}
	if !reflect.DeepEqual(asked, []Choice{choosePlanSonnet, choosePlanSonnet}) || !reflect.DeepEqual(stops, []int{3, 3}) {
		t.Fatalf("Claude was checked for %+v at stop lines %v", asked, stops)
	}
	failed := errors.New("plan status unreadable")
	_, err := s.Choose(t.Context(), ChoiceInput{Ask: claude, Key: "z", Thread: "a", Current: choosePlanSol, ClaudeOn: true,
		ClaudeOpen: func(context.Context, Choice, int) (string, error) { return "", failed }})
	if !errors.Is(err, failed) {
		t.Fatalf("a failed check answered %v", err)
	}
}

func TestSelectSlotAcceptsAModelTheSlotsName(t *testing.T) {
	s, _ := choosePlanStore(t)
	out, err := s.SelectSlot(t.Context(), "screen", "k1", "d1", "work", choosePlanSonnet)
	if err != nil {
		t.Fatal(err)
	}
	work, ok, err := s.Slot("work")
	if err != nil || !ok || work.Primary != choosePlanSonnet || work.Fallback == nil || *work.Fallback != choosePlanSol {
		t.Fatalf("work = %+v %t %v", work, ok, err)
	}
	if !reflect.DeepEqual(out.Document, Empty()) {
		t.Fatalf("the selection answered a roster: %+v", out.Document)
	}
	if _, err := s.SelectSlot(t.Context(), "screen", "k2", "d2", "work", Choice{Provider: "openai", Auth: "oauth", Model: "gpt-unknown"}); !errors.Is(err, ErrInvalidSlots) {
		t.Fatalf("a model nothing names = %v", err)
	}
}

func TestChooseDefaultWithdrawsTheConversationChoice(t *testing.T) {
	s, _ := choosePlanStore(t)
	claude := ChoiceInput{Ask: Ask{Plan: PlanClaude, Scope: "conversation"}, Key: "k1", Thread: "a", Current: choosePlanSol, ClaudeOn: true}
	if got, err := s.Choose(t.Context(), claude); err != nil || got.Result != "changed" {
		t.Fatalf("claude = %+v %v", got, err)
	}
	back := ChoiceInput{Ask: Ask{Profile: "default", Scope: "conversation"}, Key: "k2", Thread: "a", Current: choosePlanSonnet, ClaudeOn: true}
	for range 2 {
		got, err := s.Choose(t.Context(), back)
		if err != nil || got.Result != "changed" || got.Provider != "openai" || got.Model != "gpt-6.2-sol" {
			t.Fatalf("default = %+v %v", got, err)
		}
	}
	if route, err := s.ConversationRoute("a"); err != nil || route != nil {
		t.Fatalf("back to the default kept a route: %+v %v", route, err)
	}
	back.Key, back.Thread = "k3", "b"
	if got, err := s.Choose(t.Context(), back); err != nil || got.Result != "unchanged" {
		t.Fatalf("nothing to withdraw = %+v %v", got, err)
	}
	if route, err := s.ConversationRoute("b"); err != nil || route != nil {
		t.Fatalf("back to the default stored a route: %+v %v", route, err)
	}
}
