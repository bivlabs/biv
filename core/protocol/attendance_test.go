package protocol

import (
	"encoding/json"
	"testing"
)

func TestAttendanceWire(t *testing.T) {
	for _, tc := range []struct {
		params any
		legacy string
	}{
		{new(ThreadStartParams), `{"request_key":"k","workspace":"/work"}`},
		{new(TurnStartParams), `{"request_key":"k","thread":"t","text":"x"}`},
	} {
		for _, tail := range []string{"", `,"attendance":"attended"`, `,"attendance":"unattended"`} {
			wire := tc.legacy[:len(tc.legacy)-1] + tail + "}"
			if err := json.Unmarshal([]byte(wire), tc.params); err != nil {
				t.Fatal(err)
			}
			data, err := json.Marshal(tc.params)
			if err != nil || string(data) != wire {
				t.Fatalf("%T: got %s, want %s, err=%v", tc.params, data, wire, err)
			}
		}
		for _, value := range []string{`null`, `""`, `"unknown"`, `true`} {
			if err := json.Unmarshal([]byte(`{"attendance":`+value+`}`), tc.params); err == nil {
				t.Fatalf("%T accepted %s", tc.params, value)
			}
		}
	}
}
