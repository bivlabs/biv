package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
)

func TestWorkHTTPResumeRequiresReadAuthorityForOriginalSources(t *testing.T) {
	var calls atomic.Int32
	engine := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
		if calls.Add(1) > 1 {
			candidate := workCandidate("completed", "Publishing is complete.")
			candidate.ResolvesQuote = "Publishing is complete."
			return provider.Turn{Text: "Publishing is complete.", WorkDisposition: candidate}, nil
		}
		return pendingCandidate(), nil
	}})
	input := request(t)
	input.Auth, input.WorkDisposition = provider.OAuth, core.WorkDispositionRequest{Version: 1}
	original, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	workResult(t, engine, original.ID)
	item := pendingItem(t, engine, input.Workspace)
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
	token, err := control.ReadOperatorToken(directory)
	if err != nil {
		t.Fatal(err)
	}
	operator, err := store.Authenticate(token)
	if err != nil {
		t.Fatal(err)
	}
	issued, err := store.Register(operator, control.Registration{RequestID: "submit-only", ClientName: "fixture",
		Workspaces: []string{input.Workspace}, Grants: []string{"submit"}, ExpiresAt: time.Now().Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	host := httptest.NewServer((&server.Server{Engine: engine, Control: store}).Handler())
	t.Cleanup(host.Close)
	input.RequestID, input.WorkDisposition.Resume = "unreadable-resume", &item.Ref
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequestWithContext(t.Context(), "POST", host.URL+"/v1/runs", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+issued.Token)

	response, err := host.Client().Do(request)

	if err != nil {
		t.Fatal(err)
	}
	data, readErr := io.ReadAll(response.Body)
	closeErr := response.Body.Close()
	if response.StatusCode != http.StatusForbidden || readErr != nil || closeErr != nil ||
		len(engine.List()) != 1 || calls.Load() != 1 {
		t.Fatalf("submit-only capability read and resumed a source: status=%d body=%s runs=%d calls=%d read=%v close=%v",
			response.StatusCode, data, len(engine.List()), calls.Load(), readErr, closeErr)
	}
	invoke := func(method, path string, body []byte) (int, []byte) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, host.URL+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := host.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, readErr := io.ReadAll(resp.Body)
		closeErr := resp.Body.Close()
		if readErr != nil || closeErr != nil {
			t.Fatal(errors.Join(readErr, closeErr))
		}
		t.Logf("C3_HTTP %s %s status=%d body=%s", method, path, resp.StatusCode, raw)
		return resp.StatusCode, raw
	}
	status, raw := invoke("GET", "/v1/capabilities", nil)
	var capability struct {
		Features []string `json:"features"`
	}
	if status != http.StatusOK || json.Unmarshal(raw, &capability) != nil ||
		!slices.Contains(capability.Features, "runtime.work-disposition.v1") {
		t.Fatalf("feature unavailable: %s", raw)
	}
	path := "/v1/work/pending?workspace=" + url.QueryEscape(input.Workspace)
	status, raw = invoke("GET", path, nil)
	var pending core.PendingWork
	if status != http.StatusOK || json.Unmarshal(raw, &pending) != nil || len(pending.Items) != 1 || pending.Items[0].Ref != item.Ref {
		t.Fatalf("real HTTP pending view changed: %s", raw)
	}
	status, raw = invoke("POST", "/v1/runs", body)
	var attempt core.Run
	if status != http.StatusAccepted || json.Unmarshal(raw, &attempt) != nil || attempt.ID == "" {
		t.Fatalf("resume not admitted: %s", raw)
	}
	workResult(t, engine, attempt.ID)
	status, raw = invoke("GET", path, nil)
	if status != http.StatusOK || json.Unmarshal(raw, &pending) != nil || len(pending.Items) != 0 {
		t.Fatalf("HTTP resolution did not settle: %s", raw)
	}
	status, raw = invoke("POST", "/v1/runs", body)
	var replay core.Run
	if status != http.StatusAccepted || json.Unmarshal(raw, &replay) != nil || replay.ID != attempt.ID || calls.Load() != 2 {
		t.Fatalf("HTTP replay repeated work: %s calls=%d", raw, calls.Load())
	}
}

func TestWorkResumeOrdersRealRevocationAtTheAdmissionCommit(t *testing.T) {
	for _, revokeFirst := range []bool{true, false} {
		name := "commit first"
		if revokeFirst {
			name = "revoke first"
		}
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			engine := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
				calls.Add(1)
				return pendingCandidate(), nil
			}})
			input := request(t)
			input.WorkDisposition = core.WorkDispositionRequest{Version: 1}
			original, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			workResult(t, engine, original.ID)
			item := pendingItem(t, engine, input.Workspace)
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
			token, err := control.ReadOperatorToken(directory)
			if err != nil {
				t.Fatal(err)
			}
			operator, err := store.Authenticate(token)
			if err != nil {
				t.Fatal(err)
			}
			issued, err := store.Register(operator, control.Registration{RequestID: "caller", ClientName: "fixture",
				Workspaces: []string{input.Workspace}, Grants: []string{"submit", "read"}, ExpiresAt: time.Now().Add(time.Minute)})
			if err != nil {
				t.Fatal(err)
			}
			principal, err := store.Authenticate(issued.Token)
			if err != nil {
				t.Fatal(err)
			}
			input.RequestID, input.WorkDisposition.Resume = "guarded-resume", &item.Ref
			var durable atomic.Bool
			revoked := make(chan error, 1)
			access := core.WorkAccess{Commit: func(ctx context.Context, write func() error) error {
				if revokeFirst {
					if err := store.Revoke(operator, issued.Client.ID); err != nil {
						return err
					}
				}
				return principal.Commit(ctx, func() error {
					if !revokeFirst {
						started := make(chan struct{})
						go func() {
							close(started)
							err := store.Revoke(operator, issued.Client.ID)
							if err == nil && !durable.Load() {
								err = errors.New("revocation acknowledged before admission committed")
							}
							revoked <- err
						}()
						<-started
					}
					if err := write(); err != nil {
						return err
					}
					durable.Store(true)
					return nil
				})
			}}

			admitted, err := engine.SubmitWithWorkAccess(t.Context(), input, access)

			if revokeFirst {
				if !errors.Is(err, control.ErrRevoked) || len(engine.List()) != 1 || calls.Load() != 1 || durable.Load() {
					t.Fatalf("revocation-first admitted work: %+v %v calls=%d", admitted, err, calls.Load())
				}
			} else {
				if err != nil || !durable.Load() || admitted.ID == "" {
					t.Fatalf("commit-first lost its receipt: %+v %v", admitted, err)
				}
				select {
				case err := <-revoked:
					if err != nil {
						t.Fatal(err)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("authority guard did not release after admission")
				}
				workResult(t, engine, admitted.ID)
				if calls.Load() != 2 {
					t.Fatalf("committed work was repeated or cancelled by revocation: %d", calls.Load())
				}
			}
		})
	}
}
