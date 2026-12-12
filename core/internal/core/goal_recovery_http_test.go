package core_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/server"
)

func TestRecoveryHTTPKeepsPrivateProofOutOfGoalAndMemorySources(t *testing.T) {
	f := newGoalRecoveryFixture(t)
	directory := filepath.Join(t.TempDir(), "authority")
	if err := control.Initialize(directory); err != nil {
		t.Fatal(err)
	}
	store, err := control.Open(directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	operator, err := control.ReadOperatorToken(directory)
	if err != nil {
		t.Fatal(err)
	}
	host := httptest.NewServer((&server.Server{Engine: f.engine, Control: store}).Handler())
	t.Cleanup(host.Close)
	call := func(token, method, path string, body []byte, want int) []byte {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		request, err := http.NewRequestWithContext(ctx, method, host.URL+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Authorization", "Bearer "+token)
		response, err := host.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		data, readErr := io.ReadAll(response.Body)
		closeErr := response.Body.Close()
		if response.StatusCode != want || readErr != nil || closeErr != nil {
			t.Fatalf("%s %s: status=%d want=%d data=%s read=%v close=%v", method, path,
				response.StatusCode, want, data, readErr, closeErr)
		}
		return data
	}
	request := core.GoalRecoveryRequest{RequestID: "http-review",
		ExpectedControl: f.goal.ControlRevision, UncertainRun: f.goal.UncertainRun}
	body, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	path := "/v1/goals/" + f.goal.ID
	response := call(operator, "POST", path+"/recovery-review", body, 201)
	var review core.GoalRecoveryReview
	if err := json.Unmarshal(response, &review); err != nil || len(review.Confirmed) != 1 {
		t.Fatalf("actual dedicated receipt: %s %v", response, err)
	}
	policy, release, err := store.IssuePolicy(f.goal.Spec.Template.Workspace, f.goal.ID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	call(policy.Token, "POST", path+"/recovery-review", body, 403)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	streamRequest, err := http.NewRequestWithContext(ctx, "GET",
		host.URL+path+"/events?after="+fmt.Sprint(review.Sequence-1), nil)
	if err != nil {
		t.Fatal(err)
	}
	streamRequest.Header.Set("Authorization", "Bearer "+policy.Token)
	stream, err := host.Client().Do(streamRequest)
	if err != nil {
		t.Fatal(err)
	}
	line, readErr := bufio.NewReader(stream.Body).ReadBytes('\n')
	closeErr := stream.Body.Close()
	if stream.StatusCode != 200 || readErr != nil || closeErr != nil {
		t.Fatalf("public event stream: %d %v %v", stream.StatusCode, readErr, closeErr)
	}
	var public core.GoalEvent
	if err := json.Unmarshal(line, &public); err != nil || public.RecoveryReviewRef == nil ||
		public.RecoveryReviewRef.ReviewID != review.ReviewID || bytes.Contains(line, []byte("recovery-private.txt")) ||
		bytes.Contains(line, []byte(`"binding"`)) {
		t.Fatalf("goal-only stream exposed private proof or lost its reference: %s %v", line, err)
	}
	projected, err := json.Marshal(public)
	if err != nil {
		t.Fatal(err)
	}
	source := memory.Source{Workspace: f.goal.Spec.Template.Workspace, RunID: f.goal.ID,
		Sequence: review.Sequence, SHA256: fmt.Sprintf("%x", sha256.Sum256(projected))}
	key := memory.Key{Scope: "workspace", Workspace: source.Workspace, ID: "recovery-reference"}
	_, err = f.engine.Memory.Apply(t.Context(), memory.Change{Key: key, RequestID: "source",
		Content: "The recovery observation has an audit reference.",
		Metadata: &memory.Metadata{Kind: "observed", State: "active", Sources: []memory.Source{source},
			Reason: "Fixture source-reader boundary"}}, memory.Origin{Kind: "agent",
		RunID: string(f.goal.UncertainRun), ToolCallID: "source"})
	if err != nil {
		t.Fatal(err)
	}

	sourceResponse := call(policy.Token, "GET", "/v1/memory/"+key.ID+
		"/sources/0?scope=workspace&workspace="+url.QueryEscape(key.Workspace), nil, 200)

	var returned core.MemorySourceRecord
	if err := json.Unmarshal(sourceResponse, &returned); err != nil || returned.GoalEvent == nil ||
		returned.GoalEvent.RecoveryReviewRef == nil || returned.Source.SHA256 != source.SHA256 ||
		bytes.Contains(sourceResponse, []byte("recovery-private.txt")) || bytes.Contains(sourceResponse, []byte(`"binding"`)) {
		t.Fatalf("memory-source route exposed private proof or changed its source identity: %s %v", sourceResponse, err)
	}
	if f.calls.Load() != 2 {
		t.Fatalf("inspection/source lookup replayed a model: %d", f.calls.Load())
	}
	for _, value := range []string{`""`, `null`} {
		change := fmt.Sprintf(`{"request_id":"invalid","expected_control_revision":%d,"action":"resume","reconciled_run":%q,"reason":"inspect","recovery_review_id":%s}`,
			f.goal.ControlRevision, f.goal.UncertainRun, value)
		call(operator, "POST", path+"/controls", []byte(change), 400)
	}
	bad := strings.Replace(string(body), `"http-review"`, `"http-review","workspace":"/"`, 1)
	call(operator, "POST", path+"/recovery-review", []byte(bad), 400)
	change := f.resume("http-consume", review.ReviewID)
	controlBody, err := json.Marshal(change)
	if err != nil {
		t.Fatal(err)
	}
	call(operator, "POST", path+"/controls", controlBody, 201)
	change.Reason = "A different request body"
	controlBody, err = json.Marshal(change)
	if err != nil {
		t.Fatal(err)
	}
	conflict := call(operator, "POST", path+"/controls", controlBody, 409)
	var refused struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(conflict, &refused); err != nil || refused.Code != "request_conflict" {
		t.Fatalf("C2 request-ID conflict lost its code: %s %v", conflict, err)
	}
}
