package modelroster

import (
	"testing"

	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func TestPlanSwitchIsOffUntilSaidAndKeepsEachAnswer(t *testing.T) {
	s, err := OpenSQL(t.Context(), storagecheck.ProfileDB(t, t.TempDir()))
	storagecheck.OK(t, err)
	on := func(thread string) bool {
		t.Helper()
		allowed, err := s.PlanSwitch(thread)
		storagecheck.OK(t, err)
		return allowed
	}
	say := func(key, thread, answer, scope, want string) {
		t.Helper()
		got, err := s.Choose(t.Context(), ChoiceInput{Ask: Ask{Switch: answer, Scope: scope}, Key: key, Thread: thread})
		if err != nil || got.Result != want || got.Switch != answer || got.Scope != scope || got.Applies != "next_turn" {
			t.Fatalf("%s: %+v %v", key, got, err)
		}
	}
	if on("a") || on("") {
		t.Fatal("switching was on before any words")
	}
	say("k1", "a", SwitchAllow, "conversation", "changed")
	say("k1", "a", SwitchAllow, "conversation", "changed")
	say("k2", "a", SwitchAllow, "conversation", "unchanged")
	if !on("a") || on("b") || on("") {
		t.Fatal("a conversation's answer reached another conversation")
	}
	say("k3", "b", SwitchAllow, "always", "changed")
	if !on("b") || !on("c") || !on("") {
		t.Fatal("an answer from now on did not reach new conversations")
	}
	say("k4", "c", SwitchStop, "conversation", "changed")
	if on("c") || !on("d") {
		t.Fatal("a conversation's own answer did not override the one from now on")
	}
	say("k5", "a", SwitchStop, "always", "changed")
	if on("a") || on("b") || on("d") || on("c") {
		t.Fatal("stop from now on left a conversation switching")
	}
	if route, err := s.ConversationRoute("a"); err != nil || route != nil {
		t.Fatalf("a switch answer chose a route: %+v %v", route, err)
	}
}
