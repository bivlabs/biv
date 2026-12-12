package core

import (
	"encoding/json"
	"testing"
)

func TestFirstRequestTitleRunName(t *testing.T) {
	root := func(name string, loop int) Event {
		r := Run{SessionIndex: 1, Name: name, Request: Request{Prompt: "Fix the login page", Loop: LoopRequest{Version: loop}}}
		return Event{Sequence: 1, Run: &r}
	}
	for _, tc := range []struct {
		name  string
		event Event
		want  string
	}{
		{"named loop", root("nightly-build", 1), "nightly-build"},
		{"named non-loop", root("nightly-build", 0), "nightly-build"},
		{"unnamed loop", root("", 1), "Fix the login page"},
		{"unnamed non-loop", root("", 0), ""},
	} {
		if got := FirstRequestTitle(tc.event); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
	child := root("nightly-build", 1)
	child.Run.ParentRunID, child.Run.Depth = "parent", 1
	if got := FirstRequestTitle(child); got != "" {
		t.Errorf("child: got %q", got)
	}
	later := root("nightly-build", 1)
	later.Sequence = 2
	if got := FirstRequestTitle(later); got != "" {
		t.Errorf("later event: got %q", got)
	}
}

func TestTitleRunNameRecord(t *testing.T) {
	var old Run
	if err := json.Unmarshal([]byte(`{"id":"r","session_id":"s","session_index":1,"state":"completed","request":{"request_id":"q","provider":"openai","auth":"oauth","model":"m","prompt":"p","workspace":"/w","mode":"work","allow_write":false,"allow_exec":false,"max_turns":0,"max_tokens":0,"timeout_seconds":0},"created_at":"0001-01-01T00:00:00Z","updated_at":"0001-01-01T00:00:00Z","sequence":1}`), &old); err != nil {
		t.Fatal(err)
	}
	if old.Name != "" || old.Origin != "" {
		t.Fatalf("an old record has names: %+v", old)
	}
	named := old
	named.Name, named.Origin = "nightly-build", "cron"
	data, err := json.Marshal(named)
	if err != nil {
		t.Fatal(err)
	}
	var back Run
	if err := json.Unmarshal(data, &back); err != nil || back.Name != "nightly-build" || back.Origin != "cron" {
		t.Fatalf("round trip: %+v, %v", back, err)
	}
	plain, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(plain, &fields); err != nil {
		t.Fatal(err)
	}
	if _, ok := fields["name"]; ok {
		t.Fatalf("an unnamed run writes a name: %s", plain)
	}
	if _, ok := fields["origin"]; ok {
		t.Fatalf("an unnamed run writes an origin: %s", plain)
	}
	reservation, err := json.Marshal(ReservationOrigin{Session: "s", Key: "k", Digest: "d", Name: "n", Origin: "o"})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"session":"s","created_at":"0001-01-01T00:00:00Z","key":"k","digest":"d"}`; string(reservation) != want {
		t.Fatalf("reservation record: %s", reservation)
	}
}
