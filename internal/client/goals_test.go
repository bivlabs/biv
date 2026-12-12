package client

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

type goalHTTPFunc func(*http.Request) (*http.Response, error)

func (f goalHTTPFunc) RoundTrip(request *http.Request) (*http.Response, error) { return f(request) }

func TestGoalEventStreamKeepsOriginalPayloadAndLastConsumedCursor(t *testing.T) {
	first := `{"version":1,"sequence":11,"goal_id":"goal","kind":"future_observation","time":"2026-11-08T00:00:00Z","native":{"integer":9007199254740993,"opaque":[false,null,{"x":"y"}]}}`
	for _, second := range []string{
		`{"version":1,"sequence":13,"goal_id":"goal","kind":"future_observation","time":"2026-11-08T00:00:00Z"}`,
		`{"version":1,"sequence":12,"goal_id":"other","kind":"future_observation","time":"2026-11-08T00:00:00Z"}`,
	} {
		c := &Client{http: &http.Client{Transport: goalHTTPFunc(func(request *http.Request) (*http.Response, error) {
			if request.Method != http.MethodGet || request.URL.Path != "/v1/goals/goal/events" || request.URL.Query().Get("after") != "10" {
				t.Fatalf("stream did not request the selected cursor: %s %s", request.Method, request.URL)
			}
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header),
				Body: io.NopCloser(strings.NewReader(first + "\n" + second + "\n")), Request: request}, nil
		})}}
		received := 0
		cursor, err := c.GoalEvents(t.Context(), "goal", 10, func(event protocol.GoalEvent) error {
			received++
			raw, err := json.Marshal(event)
			if err != nil || !bytes.Equal(raw, []byte(first)) {
				t.Fatalf("original goal event changed: %s %v", raw, err)
			}
			return nil
		})
		if !errors.Is(err, protocol.ErrProtocol) || cursor != 11 || received != 1 {
			t.Fatalf("stream accepted a gap or another goal: cursor=%d received=%d err=%v", cursor, received, err)
		}
	}
}

func TestGoalControlsRejectAutomaticApprovalBeforeSending(t *testing.T) {
	c := &Client{http: &http.Client{Transport: goalHTTPFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("invalid control crossed the HTTP boundary")
		return nil, errors.New("unexpected request")
	})}}
	for _, change := range []protocol.GoalChange{
		{RequestID: "approval", ExpectedControl: 1, Action: "approve"},
		{RequestID: "resume", ExpectedControl: 1, Action: "resume", Grants: &protocol.GoalGrants{Exec: true}},
		{RequestID: "assign", ExpectedControl: 1, Action: "assign"},
		{RequestID: "stale", Action: "stop"},
	} {
		if _, err := c.ChangeGoal(t.Context(), "goal", change); !errors.Is(err, protocol.ErrInvalid) {
			t.Fatalf("unsupported control passed validation: %+v %v", change, err)
		}
	}
}

func TestRecoveryReviewReferenceIsNeverSilentlyDropped(t *testing.T) {
	for _, tc := range []struct {
		name, action, reference string
		valid                   bool
	}{
		{"bound resume", "resume", `"inspect-1"`, true},
		{"empty is not legacy", "resume", `""`, false},
		{"null is not legacy", "resume", `null`, false},
		{"another action", "pause", `"inspect-1"`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"request_id":"resume-1","expected_control_revision":7,"action":"` + tc.action + `","reason":"Reviewed local effects","recovery_review_id":` + tc.reference
			if tc.action == "resume" {
				body += `,"reconciled_run":"interrupted-run"`
			}
			body += `}`
			var change protocol.GoalChange
			err := json.Unmarshal([]byte(body), &change)
			if err == nil {
				err = change.Validate()
			}
			if (err == nil) != tc.valid {
				t.Fatalf("reference validity: %v", err)
			}
			if tc.valid {
				encoded, err := json.Marshal(change)
				if err != nil || !bytes.Contains(encoded, []byte(`"recovery_review_id":"inspect-1"`)) {
					t.Fatalf("recovery binding was dropped: %s %v", encoded, err)
				}
			}
		})
	}
	decoder := json.NewDecoder(strings.NewReader(`{"request_id":"r","expected_control_revision":1,"action":"resume","reconciled_run":"run","reason":"reviewed","recovery_review_id":"review","unexpected":true}`))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(new(protocol.GoalChange)); err == nil {
		t.Fatal("the reference decoder weakened strict control input parsing")
	}
}

func TestRecoveryReviewBindsItsObservationAndKeepsUnknownFields(t *testing.T) {
	request := protocol.GoalRecoveryRequest{RequestID: "inspect-1", ExpectedControl: 7, UncertainRun: "interrupted-run"}
	fileFact := `{"kind":"file_applied_and_matches","path":"notes.txt","run_id":"interrupted-run","started_sequence":11,"finished_sequence":12}`
	base := `{"version":1,"review_id":"inspect-1","goal_id":"goal","sequence":43,"control_revision":7,"uncertain_run":"interrupted-run","operation_id":"op-1",` +
		`"target":{"workspace":"/work","scope":{"paths":["notes.txt"]},"complete":true,"sha256":"` + strings.Repeat("a", 64) + `"},` +
		`"confirmed":[` + fileFact + `],"unconfirmed":[],"allowed_actions":["defer","resume"],"future":9007199254740993}`
	reply := base
	c := &Client{http: &http.Client{Transport: goalHTTPFunc(func(r *http.Request) (*http.Response, error) {
		data, status := reply, http.StatusCreated
		if r.Method != http.MethodPost || r.URL.Path != "/v1/goals/goal/recovery-review" {
			t.Fatalf("unexpected recovery route: %s %s", r.Method, r.URL)
		}
		var body map[string]json.RawMessage
		if json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 3 ||
			string(body["request_id"]) != `"inspect-1"` || string(body["expected_control_revision"]) != "7" ||
			string(body["uncertain_run"]) != `"interrupted-run"` {
			t.Fatalf("review supplied new authority or lost identity: %v", body)
		}
		return &http.Response{StatusCode: status, Header: make(http.Header),
			Body: io.NopCloser(strings.NewReader(data)), Request: r}, nil
	})}}
	review, err := c.ReviewGoalRecovery(t.Context(), "goal", request)
	raw, marshalErr := json.Marshal(review)
	if err != nil || marshalErr != nil || !review.CanResume() || !bytes.Equal(raw, []byte(base)) {
		t.Fatalf("recorded review changed: %s %v %v", raw, err, marshalErr)
	}
	for _, pair := range [][2]string{
		{`"goal_id":"goal"`, `"goal_id":"other"`}, {`"review_id":"inspect-1"`, `"review_id":"other"`},
		{`"control_revision":7`, `"control_revision":8`}, {`"uncertain_run":"interrupted-run"`, `"uncertain_run":"other"`},
		{`"version":1`, `"version":2`}, {`"sequence":43`, `"sequence":0`},
		{`"finished_sequence":12`, `"finished_sequence":11`}, {`"unconfirmed":[]`, `"unconfirmed":null`},
		{`"operation_id":"op-1"`, `"operation_id":""`}, {`"allowed_actions":["defer","resume"]`, `"allowed_actions":["resume"]`},
	} {
		reply = strings.Replace(base, pair[0], pair[1], 1)
		if _, err := c.ReviewGoalRecovery(t.Context(), "goal", request); !errors.Is(err, protocol.ErrProtocol) {
			t.Errorf("accepted changed review %s: %v", pair[0], err)
		}
	}
	for _, limited := range []string{
		strings.Replace(base, fileFact, `{"kind":"command_finished","run_id":"interrupted-run","sequence":12,"exit_code":0}`, 1),
		strings.Replace(base, `"file_applied_and_matches"`, `"future_effect"`, 1),
		strings.Replace(base, `"unconfirmed":[]`, `"unconfirmed":[{"kind":"external_outcome_unknown"}]`, 1),
		strings.Replace(base, `"confirmed":[`+fileFact+`]`, `"confirmed":[]`, 1),
	} {
		reply = limited
		got, err := c.ReviewGoalRecovery(t.Context(), "goal", request)
		if err != nil || got.CanResume() {
			t.Fatalf("incomplete or unknown evidence offered resume: %+v %v", got, err)
		}
	}
}

func TestRecoveryPublicReferenceKeepsTheOriginalEvent(t *testing.T) {
	raw := `{"version":1,"sequence":43,"goal_id":"goal","kind":"recovery_reviewed","time":"2026-11-24T06:00:00Z","recovery_review_ref":{"review_id":"inspect-1","control_revision":7},"future":9007199254740993}`
	var event protocol.GoalEvent
	if err := json.Unmarshal([]byte(raw), &event); err != nil {
		t.Fatal(err)
	}
	encoded, err := event.MarshalJSON()
	if err != nil || string(encoded) != raw || event.RecoveryReviewRef == nil ||
		event.RecoveryReviewRef.ReviewID != "inspect-1" || event.RecoveryReviewRef.ControlRevision != 7 {
		t.Fatalf("public reference or unknown fields changed: %s %v", encoded, err)
	}
	for _, invalid := range []string{
		strings.Replace(raw, `"control_revision":7`, `"control_revision":0`, 1),
		strings.Replace(raw, `{"review_id":"inspect-1","control_revision":7}`, `null`, 1),
	} {
		if err := json.Unmarshal([]byte(invalid), &event); !errors.Is(err, protocol.ErrProtocol) {
			t.Fatalf("accepted an unbound recovery event: %v", err)
		}
	}
}
