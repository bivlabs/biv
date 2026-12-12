package cli_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

func TestReviewAndAcceptancePreserveCompleteReceipts(t *testing.T) {
	hash := strings.Repeat("a", 64)
	review := `{"sequence":8,"run_id":"R1","kind":"review_created","review":{"request_id":"review-once","baseline_sequence":2,"target":{"complete":true,"sha256":"` + hash + `"},"checks":[{"reference":{"run_id":"R1","sequence":6},"binding":"same_observed_state","receipt":{"exit_code":0,"output":"/w==","native":9007199254740993}}],"future":{"retained":9007199254740993}}}`
	acceptance := `{"sequence":9,"run_id":"R1","kind":"acceptance_recorded","acceptance":{"request_id":"accept-once","review_sequence":8,"target_sha256":"` + hash + `","source":"local_api","human_identity":"unverified","future":[9007199254740993]}}`
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("unexpected method: %s", r.Method)
		}
		var body json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		switch r.URL.Path {
		case "/v1/runs/R1/reviews":
			equalJSON(t, body, `{"request_id":"review-once","checks":[{"run_id":"R1","sequence":6}]}`)
			sendJSON(t, w, review)
		case "/v1/runs/R1/acceptances":
			equalJSON(t, body, `{"request_id":"accept-once","review_sequence":8}`)
			sendJSON(t, w, acceptance)
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
	})
	output, err := h.run(bounded(t), "review", "--request-id", "review-once", "--check", "6", "R1")
	if err != nil {
		t.Fatal(err)
	}
	equalJSON(t, output, review)
	output, err = h.run(bounded(t), "accept", "--request-id", "accept-once", "--review-sequence", "8", "R1")
	if err != nil {
		t.Fatal(err)
	}
	equalJSON(t, output, acceptance)
}

func TestReviewAndAcceptanceRejectUnboundReceipts(t *testing.T) {
	hash := strings.Repeat("b", 64)
	validReview := `{"sequence":8,"run_id":"R1","kind":"review_created","review":{"request_id":"q","baseline_sequence":2,"target":{"complete":true,"sha256":"` + hash + `"},"checks":[{"reference":{"run_id":"R1","sequence":6}}]}}`
	validAcceptance := `{"sequence":9,"run_id":"R1","kind":"acceptance_recorded","acceptance":{"request_id":"q","review_sequence":8,"target_sha256":"` + hash + `","source":"local_api","human_identity":"unverified"}}`
	for _, tc := range []struct {
		name, body string
		accept     bool
	}{
		{"wrong run", strings.Replace(validReview, `"run_id":"R1"`, `"run_id":"R2"`, 1), false},
		{"wrong kind", strings.Replace(validReview, "review_created", "state", 1), false},
		{"wrong request", strings.Replace(validReview, `"request_id":"q"`, `"request_id":"x"`, 1), false},
		{"wrong selected event", strings.Replace(validReview, `"sequence":6`, `"sequence":5`, 1), false},
		{"future baseline", strings.Replace(validReview, `"baseline_sequence":2`, `"baseline_sequence":9`, 1), false},
		{"missing complete hash", strings.Replace(validReview, hash, "", 1), false},
		{"missing acceptance", `{"sequence":9,"run_id":"R1","kind":"acceptance_recorded"}`, true},
		{"different review", strings.Replace(validAcceptance, `"review_sequence":8`, `"review_sequence":7`, 1), true},
		{"unbound target", strings.Replace(validAcceptance, hash, "bad", 1), true},
		{"claimed human identity", strings.Replace(validAcceptance, "unverified", "verified", 1), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) { sendJSON(t, w, tc.body) })
			c := client.New(h.socket)
			var err error
			if tc.accept {
				_, err = c.Accept(bounded(t), "R1", protocol.AcceptanceRequest{RequestID: "q", ReviewSequence: 8})
			} else {
				_, err = c.Review(bounded(t), "R1", protocol.ReviewRequest{RequestID: "q", Checks: []protocol.CheckRef{{RunID: "R1", Sequence: 6}}})
			}
			if !errors.Is(err, protocol.ErrProtocol) {
				t.Fatalf("unbound response accepted: %v", err)
			}
		})
	}
}

func TestInvalidReviewCommandsNeverContactCore(t *testing.T) {
	var calls atomic.Int32
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(500) })
	for _, args := range [][]string{
		{"review"}, {"review", "../R"}, {"review", "--check", "0", "R"},
		{"review", "--check", "1", "--check", "1", "R"},
		{"accept", "R"}, {"accept", "--review-sequence", "1", "../R"},
		{"accept", "--review-sequence", "1", "--request-id", "../id", "R"},
	} {
		if _, err := h.run(bounded(t), args...); err == nil {
			t.Fatalf("invalid arguments accepted: %v", args)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("invalid command contacted runtime %d times", calls.Load())
	}
}

func TestEvidenceScopeIsExplicitAndValidatedBeforeSubmission(t *testing.T) {
	for _, scope := range []protocol.EvidenceScope{
		{}, {Paths: []string{"../outside"}}, {Paths: []string{"."}, Exclude: []string{"/absolute"}},
		{Paths: []string{strings.Repeat("x", 1025)}}, {Paths: []string{"a/./b"}},
	} {
		if !errors.Is(scope.Validate(), protocol.ErrInvalid) {
			t.Fatalf("invalid evidence scope accepted: %+v", scope)
		}
	}
	scope := protocol.EvidenceScope{Paths: []string{".", "a file.txt"}, Exclude: []string{".git", "bin"}}
	if err := scope.Validate(); err != nil {
		t.Fatal(err)
	}
	var received protocol.Request
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Error(err)
		}
		sendJSON(t, w, `{"id":"R1","state":"running","sequence":1}`)
	})
	_, err := h.run(bounded(t), "run", "--provider", "openai", "--auth", "api-key",
		"--model", "fixture", "--workspace", t.TempDir(), "--prompt", "inspect",
		"--evidence", ".", "--evidence-exclude", ".git", "--allow-write=false", "--allow-exec=false", "--detach")
	if err != nil {
		t.Fatal(err)
	}
	if received.Evidence == nil || len(received.Evidence.Paths) != 1 || received.Evidence.Paths[0] != "." ||
		len(received.Evidence.Exclude) != 1 || received.Evidence.Exclude[0] != ".git" ||
		received.AllowWrite || received.AllowExec {
		t.Fatalf("evidence scope or permission boundary changed: %+v", received)
	}
}
