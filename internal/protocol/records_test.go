package protocol

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

func TestRunDecodesTheFailureRecordAndRejectsMalformedOnes(t *testing.T) {
	const receipt = `{"id":"run_1","state":"failed","sequence":7,"error":"model turn: cut","native":{"kept":true},` +
		`"failure":{"category":"output_limit","action":"stop","turn":2,"attempt":1,` +
		`"effects":{"writes":1,"commands":0,"tasks":0},"retry_safe":false,"transient":false,` +
		`"limit":{"name":"max_tokens","value":4096}}}`
	var run Run
	if err := json.Unmarshal([]byte(receipt), &run); err != nil {
		t.Fatal(err)
	}
	want := RunFailure{Category: "output_limit", Action: "stop", Turn: 2, Attempt: 1,
		Effects: RunEffects{Writes: 1}, Limit: &RunLimit{Name: "max_tokens", Value: 4096}}
	if run.Failure == nil || !reflect.DeepEqual(*run.Failure, want) {
		t.Fatalf("failure = %+v, want %+v", run.Failure, want)
	}
	if encoded, err := json.Marshal(run); err != nil || string(encoded) != receipt {
		t.Fatalf("receipt was not preserved: %s, %v", encoded, err)
	}
	var older Run
	if err := json.Unmarshal([]byte(`{"id":"run_1","state":"failed","sequence":7,"error":"x"}`), &older); err != nil || older.Failure != nil {
		t.Fatalf("a receipt without a failure record: %+v, %v", older.Failure, err)
	}
	for _, failure := range []string{
		`{"effects":{"writes":0,"commands":0,"tasks":0}}`,
		`{"category":"unknown","effects":{"writes":-1,"commands":0,"tasks":0}}`,
		`{"category":"deadline","effects":{"writes":0,"commands":0,"tasks":0},"limit":{"value":1}}`,
		`{"category":"rate_limit","effects":{"writes":0,"commands":0,"tasks":0},"retry_after_ms":-5}`,
	} {
		err := json.Unmarshal([]byte(`{"id":"run_1","state":"failed","sequence":7,"failure":`+failure+`}`), &run)
		if !errors.Is(err, ErrProtocol) {
			t.Errorf("malformed failure %s was accepted: %v", failure, err)
		}
	}
}
