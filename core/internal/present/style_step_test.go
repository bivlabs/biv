package present

import "testing"

func TestStyleStepShowsAsLookingAtAPage(t *testing.T) {
	want, _ := loopPhrase("browser_layout")
	if got, ok := loopPhrase("browser_style"); !ok || got != want {
		t.Fatalf("browser_style phrase %v %t, want %v", got, ok, want)
	}
}
