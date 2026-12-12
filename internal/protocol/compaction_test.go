package protocol

import (
	"errors"
	"testing"
)

func TestCompactionModeAndAmountsAreValidated(t *testing.T) {
	for _, test := range []struct {
		mode          string
		reserve, keep int64
		ok            bool
	}{
		{"", 0, 0, true},
		{CompactionAuto, 16384, 20000, true},
		{CompactionOff, 0, 0, true},
		{"sometimes", 0, 0, false},
		{"", -1, 0, false},
		{"", 0, 1<<30 + 1, false},
	} {
		request := Request{RequestID: "compaction", Provider: "openai", Auth: "oauth", Model: "fixture",
			Prompt: "Build the page", Workspace: t.TempDir(), Mode: "work", MaxRetries: DefaultMaxRetries,
			Compaction: test.mode, CompactionReserve: test.reserve, CompactionKeep: test.keep}
		err := request.Validate()
		if (err == nil) != test.ok || err != nil && !errors.Is(err, ErrInvalid) {
			t.Fatalf("%+v: %v, want ok %t", test, err, test.ok)
		}
	}
}
