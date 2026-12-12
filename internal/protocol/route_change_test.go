package protocol

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestDecodeRouteChangeReadsOnlyARouteChangeRecord(t *testing.T) {
	const change = `"route_change":{"from":{"provider":"openai","auth":"oauth","model":"a"},` +
		`"to":{"provider":"anthropic","auth":"oauth","model":"b"},"account_changed":true,"dropped_provider_state":3,"restored_provider_state":2}`
	decode := func(raw string) (RouteChange, error) {
		var event Event
		if err := json.Unmarshal([]byte(raw), &event); err != nil {
			t.Fatal(err)
		}
		return DecodeRouteChange(event)
	}
	got, err := decode(`{"sequence":2,"run_id":"run","kind":"context_route_changed",` + change + `}`)
	if err != nil || got.From.Model != "a" || got.To.Provider != "anthropic" || got.To.Model != "b" ||
		!got.AccountChanged || got.DroppedProviderState != 3 || got.RestoredProviderState != 2 {
		t.Fatalf("route change was not read: %+v, %v", got, err)
	}
	for _, raw := range []string{
		`{"sequence":2,"run_id":"run","kind":"context_compacted",` + change + `}`,
		`{"sequence":2,"run_id":"run","kind":"context_route_changed"}`,
	} {
		if _, err := decode(raw); !errors.Is(err, ErrProtocol) {
			t.Fatalf("another record was read as a route change: %v", err)
		}
	}
}

func TestDecodeProviderStateDropReadsOnlyItsOwnRecord(t *testing.T) {
	decode := func(raw string) (ProviderStateDrop, error) {
		var event Event
		if err := json.Unmarshal([]byte(raw), &event); err != nil {
			t.Fatal(err)
		}
		return DecodeProviderStateDrop(event)
	}
	got, err := decode(`{"sequence":7,"run_id":"run","kind":"context_provider_state_dropped","provider_state_drop":{"dropped":4}}`)
	if err != nil || got.Dropped != 4 {
		t.Fatalf("the drop was not read: %+v, %v", got, err)
	}
	for _, raw := range []string{
		`{"sequence":7,"run_id":"run","kind":"context_route_changed","provider_state_drop":{"dropped":4}}`,
		`{"sequence":7,"run_id":"run","kind":"context_provider_state_dropped"}`,
		`{"sequence":7,"run_id":"run","kind":"context_provider_state_dropped","provider_state_drop":{"dropped":-1}}`,
	} {
		if _, err := decode(raw); !errors.Is(err, ErrProtocol) {
			t.Fatalf("another record was read as a provider state drop: %v", err)
		}
	}
}
