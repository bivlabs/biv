package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/skills"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

type silentDeltaBackend struct {
	approvalBackend
	ready, emit, staged, finish chan struct{}
}

func (b *silentDeltaBackend) Complete(ctx context.Context, _ provider.Input, emit func(string) error) (provider.Turn, error) {
	close(b.ready)
	select {
	case <-b.emit:
	case <-ctx.Done():
		return provider.Turn{}, ctx.Err()
	}
	if err := emit("preview"); err != nil {
		return provider.Turn{}, err
	}
	close(b.staged)
	select {
	case <-b.finish:
		return provider.Turn{Text: "answer"}, nil
	case <-ctx.Done():
		return provider.Turn{}, ctx.Err()
	}
}

type deltaResponse struct {
	*httptest.ResponseRecorder
	flushed chan string
}

func (w *deltaResponse) Flush() {
	w.ResponseRecorder.Flush()
	w.flushed <- w.Body.String()
}

func TestJournalHTTPDoesNotExposeStagedDelta(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &silentDeltaBackend{ready: make(chan struct{}), emit: make(chan struct{}), staged: make(chan struct{}), finish: make(chan struct{})}
		e, err := activefixture.New(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: capabilityCredentials{},
			Backends: map[provider.Name]provider.Backend{provider.OpenAI: b}})
		if err != nil {
			t.Fatal(err)
		}
		defer e.Close()
		defer close(b.finish)
		run, err := e.Submit(t.Context(), scopedRequest(canonicalTestWorkspace(t), "silent"))
		if err != nil {
			t.Fatal(err)
		}
		<-b.ready
		head, changed, err := e.Status(run.ID)
		if err != nil {
			t.Fatal(err)
		}
		close(b.emit)
		<-b.staged
		handler := operatorHandler(t, e)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		req := httptest.NewRequestWithContext(ctx, "GET", fmt.Sprintf("/v1/runs/%s/events?after=%d", run.ID, head.Sequence), nil)
		response := &deltaResponse{httptest.NewRecorder(), make(chan string, 2)}
		done := make(chan struct{})
		go func() { defer close(done); handler.ServeHTTP(response, req) }()
		defer func() { cancel(); <-done }()
		if prefix := <-response.flushed; prefix != "" {
			t.Fatalf("HTTP exposed staged data: %q", prefix)
		}
		<-changed
		body := <-response.flushed
		var event core.Event
		if err := json.Unmarshal([]byte(body), &event); err != nil || event.Sequence != head.Sequence+1 || event.Text != "preview" {
			t.Fatalf("HTTP did not deliver the committed preview: %q %v", body, err)
		}
	})
}

type batchStreamBackend struct {
	approvalBackend
	midpoint chan struct{}
	resume   <-chan struct{}
	ended    chan struct{}
	outcome  core.State
	calls    atomic.Int32
}

func (b *batchStreamBackend) Complete(ctx context.Context, _ provider.Input, emit func(string) error) (provider.Turn, error) {
	b.calls.Add(1)
	for i := 0; i < 300; i++ {
		if err := emit(fmt.Sprintf("delta-%d", i)); err != nil {
			return provider.Turn{}, err
		}
		if i == 127 {
			close(b.midpoint)
			select {
			case <-b.resume:
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			}
		}
	}
	if b.outcome == core.Failed {
		return provider.Turn{}, provider.ErrInvalidInput
	}
	return provider.Turn{Text: "finished"}, nil
}

func (b *batchStreamBackend) EndRun(string) { close(b.ended) }

func TestJournalHTTPBatchesDrainBeforeWaitingForConcurrentAppend(t *testing.T) {
	for _, outcome := range []core.State{core.Completed, core.Failed, core.Cancelled} {
		t.Run(string(outcome), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			resume := make(chan struct{})
			var once sync.Once
			unblock := func() { once.Do(func() { close(resume) }) }
			defer unblock()
			backend := &batchStreamBackend{midpoint: make(chan struct{}), resume: resume,
				ended: make(chan struct{}), outcome: outcome}
			store, token := fixtureAuthority(t)
			config := core.Config{Directory: t.TempDir(), Control: store,
				Credentials: capabilityCredentials{}, Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend}}
			engine, err := activefixture.New(t, ctx, config)
			if err != nil {
				t.Fatal(err)
			}
			closeEngine := sync.OnceValue(engine.Close)
			t.Cleanup(func() {
				if err := closeEngine(); err != nil {
					t.Error(err)
				}
			})
			f := &capabilityFixture{engine: engine, store: store, operator: token}
			f.host = httptest.NewServer((&server.Server{Engine: engine, Control: store}).Handler())
			t.Cleanup(f.host.Close)
			workspace := canonicalTestWorkspace(t)
			skillFixture(t, filepath.Join(workspace, ".agents", "skills"), "sample",
				"---\nname: sample\ndescription: Optional fixture guidance\n---\nFixture body.")
			if _, err := engine.Skills.DecideFolderSkills(ctx, workspace, skills.FolderAllowed); err != nil {
				t.Fatal(err)
			}
			doc, err := engine.Skills.Get(ctx, workspace, "workspace", "sample")
			if err != nil {
				t.Fatal(err)
			}
			client := f.register(t, workspace, "read", "submit")
			input := scopedRequest(workspace, "stream")
			input.AutoSkills = &core.AutoSkillPolicy{Candidates: []skills.Ref{
				{Scope: doc.Scope, ID: doc.ID, SHA256: doc.SHA256},
			}, MaxCalls: 1, MaxBytes: 4096}
			run := f.submit(t, client.Token, input)
			select {
			case <-backend.midpoint:
			case <-ctx.Done():
				t.Fatal("provider fixture did not reach the batch boundary")
			}
			request, err := http.NewRequestWithContext(ctx, "GET", f.host.URL+"/v1/runs/"+string(run.ID)+"/events", nil)
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Authorization", "Bearer "+client.Token)
			response, err := f.host.Client().Do(request)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			if response.StatusCode != 200 {
				t.Fatal(response.StatusCode)
			}
			decoder := json.NewDecoder(response.Body)
			var sequence, terminal, unused, audit uint64
			var records [][]byte
			deltas := 0
			for {
				var raw json.RawMessage
				err := decoder.Decode(&raw)
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				records = append(records, raw)
				var event core.Event
				if err := json.Unmarshal(raw, &event); err != nil {
					t.Fatal(err)
				}
				sequence++
				if event.Sequence != sequence {
					t.Fatalf("cursor gap or duplicate: got %d want %d", event.Sequence, sequence)
				}
				if strings.HasPrefix(event.Text, "delta-") {
					if event.Text != fmt.Sprintf("delta-%d", deltas) {
						t.Fatalf("delta order changed at %d: %q", deltas, event.Text)
					}
					deltas++
					if deltas == 128 {
						if outcome == core.Cancelled {
							if err := engine.Cancel(run.ID); err != nil {
								t.Fatal(err)
							}
						} else {
							unblock()
						}
					}
				}
				if event.SkillSelection != nil && event.SkillSelection.Outcome == "not-used" {
					if unused != 0 || event.SkillSelection.Calls != 0 {
						t.Fatal("unused selection was duplicated or claimed an attempt")
					}
					unused = event.Sequence
				}
				if event.Audit != nil {
					audit = event.Sequence
				}
				if event.Run != nil && event.Run.State != core.Running {
					if terminal != 0 || event.Run.State != outcome {
						t.Fatalf("terminal outcome changed: %+v", event.Run)
					}
					terminal = event.Sequence
				}
			}
			select {
			case <-backend.ended:
			case <-ctx.Done():
				t.Fatal("run finalization did not finish")
			}
			head, _, err := engine.Status(run.ID)
			wantDeltas := 300
			if outcome == core.Cancelled {
				wantDeltas = 128
			}
			if err != nil || head.State != outcome || head.Sequence != sequence || terminal != sequence || deltas != wantDeltas {
				t.Fatalf("stream ended before draining the terminal head: state=%s head=%d cursor=%d terminal=%d deltas=%d: %v",
					head.State, head.Sequence, sequence, terminal, deltas, err)
			}
			if unused == 0 || unused >= terminal {
				t.Fatalf("skill bookkeeping followed terminal delivery: unused=%d terminal=%d", unused, terminal)
			}
			if outcome == core.Completed && (audit != terminal-1 || unused >= audit) ||
				outcome != core.Completed && (audit != 0 || head.Error == "") {
				t.Fatalf("terminal evidence changed: state=%s audit=%d unused=%d terminal=%d error=%q",
					head.State, audit, unused, terminal, head.Error)
			}
			f.host.Close()
			if err := closeEngine(); err != nil {
				t.Fatal(err)
			}
			reopened, err := activefixture.New(t, ctx, config)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := reopened.Close(); err != nil {
					t.Error(err)
				}
			})
			f.engine = reopened
			f.host = httptest.NewServer((&server.Server{Engine: reopened, Control: store}).Handler())
			t.Cleanup(f.host.Close)
			for _, after := range []uint64{0, unused - 1, terminal} {
				data := f.call(t, client.Token, "GET", fmt.Sprintf("/v1/runs/%s/events?after=%d", run.ID, after), nil, 200)
				replay := append(bytes.Join(records[after:], []byte{'\n'}), '\n')
				if after == terminal {
					replay = nil
				}
				if !bytes.Equal(data, replay) {
					t.Fatalf("reopened stream changed original records after %d", after)
				}
			}
			repeated := f.submit(t, client.Token, input)
			if repeated.ID != run.ID || repeated.State != outcome || repeated.Sequence != terminal || backend.calls.Load() != 1 {
				t.Fatalf("replay changed the terminal receipt or reran work: %+v, calls=%d", repeated, backend.calls.Load())
			}
		})
	}
}
