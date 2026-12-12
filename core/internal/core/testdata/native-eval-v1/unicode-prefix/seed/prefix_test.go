package prefix

import "testing"

func TestASCII(t *testing.T) {
	if got := Prefix("abcdef", 3); got != "abc" {
		t.Fatalf("Prefix returned %q", got)
	}
	if got := Prefix("ab", 9); got != "ab" {
		t.Fatalf("Prefix changed a short string: %q", got)
	}
}
