package protocol

import (
	"encoding/json"
	"testing"
)

func TestComputerWantedWire(t *testing.T) {
	const without = `{"available":true,"active":false,"paused":false,"display":{"title":"t"}}`
	var computer Computer
	if err := json.Unmarshal([]byte(without), &computer); err != nil {
		t.Fatal(err)
	}
	if computer.Wanted != "" {
		t.Fatalf("wanted = %q, want empty", computer.Wanted)
	}
	got, err := json.Marshal(computer)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != without {
		t.Fatalf("without wanted = %s, want %s", got, without)
	}

	const with = `{"available":true,"active":false,"paused":false,"display":{"title":"t"},"wanted":"th_1"}`
	if err := json.Unmarshal([]byte(with), &computer); err != nil {
		t.Fatal(err)
	}
	if computer.Wanted != ThreadID("th_1") {
		t.Fatalf("wanted = %q, want th_1", computer.Wanted)
	}
	got, err = json.Marshal(computer)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != with {
		t.Fatalf("with wanted = %s, want %s", got, with)
	}
}
