package protocol

import (
	"encoding/json"
	"testing"
)

func TestRunReceiptWire(t *testing.T) {
	for _, wire := range []string{
		`{"outcome":"empty"}`,
		`{"outcome":"needs_answer","reason":"choice","report":"r","changes":["src/a"],` +
			`"checks":[{"name":"c","status":"unchecked"}],"open_questions":[{"id":"q","text":"?"}],` +
			`"plan_use":[{"provider":"p","windows":[{"window":"weekly","before_used_percent":2,"after_used_percent":3,` +
			`"resets_at":"2030-01-01T00:00:00Z","estimated_used_percent":0}]}]}`,
	} {
		var receipt RunReceipt
		if err := json.Unmarshal([]byte(wire), &receipt); err != nil {
			t.Fatal(err)
		}
		got, err := json.Marshal(receipt)
		if err != nil || string(got) != wire {
			t.Fatalf("round trip: got %s, want %s, err=%v", got, wire, err)
		}
	}
}
