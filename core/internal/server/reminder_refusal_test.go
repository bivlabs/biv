package server_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
)

func TestSubmittedRequestNeverCarriesAReminder(t *testing.T) {
	f := newExportFixture(t)
	place := canonicalTestWorkspace(t)
	client := f.register(t, place, "read", "submit")

	typed := scopedRequest(place, "typed-reminder")
	typed.Reminder = &core.ReminderOrigin{ID: "rem-forged", Due: time.Now().UTC(), Missed: 1}
	f.call(t, client.Token, http.MethodPost, "/v1/runs", typed, http.StatusBadRequest)

	raw, err := json.Marshal(scopedRequest(place, "raw-reminder"))
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	body["reminder"] = map[string]any{"id": "rem-forged", "due": "2026-12-07T09:00:00Z", "missed": 1}
	f.call(t, client.Token, http.MethodPost, "/v1/runs", body, http.StatusBadRequest)

	plain := f.submit(t, client.Token, scopedRequest(place, "plain"))
	for _, run := range f.engine.List() {
		if run.Request.Reminder != nil || run.ID != plain.ID {
			t.Fatalf("a submitted body started or marked a reminder run: %+v", run)
		}
	}
}
