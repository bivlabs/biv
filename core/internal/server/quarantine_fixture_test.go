package server_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

func quarantineFixture(t *testing.T, opaque bool) (*capabilityFixture, *capabilityBackend, string, string, core.Request) {
	t.Helper()
	directory := t.TempDir()
	a, b := canonicalTestWorkspace(t), canonicalTestWorkspace(t)
	for _, folder := range []string{"runs", "processes"} {
		if err := os.MkdirAll(filepath.Join(directory, folder), 0700); err != nil {
			t.Fatal(err)
		}
	}
	goodRequest, err := core.ParseRequest(scopedRequest(b, "good-receipt"))
	if err != nil {
		t.Fatal(err)
	}
	good := core.Run{ID: "good", SessionID: "good-session", SessionIndex: 1, State: core.Completed, Request: goodRequest}
	raw, err := json.Marshal(core.Event{Sequence: 1, RunID: good.ID, Kind: "state", Run: &good})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "runs", "good.jsonl"), append(raw, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	badRequest, err := core.ParseRequest(scopedRequest(a, "damaged-request"))
	if err != nil {
		t.Fatal(err)
	}
	bad := core.Run{ID: "damaged-run", SessionID: "damaged-session", SessionIndex: 1, State: core.Running, Request: badRequest}
	raw, err = json.Marshal(core.Event{Sequence: 1, RunID: bad.ID, Kind: "state", Run: &bad})
	if err != nil {
		t.Fatal(err)
	}
	raw = append(raw, []byte("\n{\"sequence\":2,\"never-expose-this\":}\n")...)
	if opaque {
		raw = []byte("{\"sequence\":1,\"never-expose-this\":}\n")
	}
	originals := map[string][]byte{filepath.Join(directory, "runs", "damaged-run.jsonl"): raw}
	if !opaque {
		process := processes.Record{ID: "damaged-process", State: processes.Running,
			Owner:   processes.Owner{RunID: string(bad.ID), Workspace: a, SessionID: string(bad.SessionID)},
			Request: processes.Start{RequestID: "damaged-start", Argv: []string{"must-not-execute"}, Timeout: 10}}
		raw, err = json.Marshal(processes.Event{Sequence: 1, ProcessID: process.ID, Kind: "state", Process: &process})
		if err != nil {
			t.Fatal(err)
		}
		originals[filepath.Join(directory, "processes", "damaged-process.jsonl")] =
			append(raw, []byte("\n{\"sequence\":2,\"broken\":}\n")...)
		key := core.QueueKey{Workspace: a, SessionID: bad.SessionID}
		queued := scopedRequest(a, "queued-follow-up")
		queued.SessionID = bad.SessionID
		intact := scopedRequest(a, "queued-intact")
		intact.SessionID = bad.SessionID
		var journal []byte
		for i, event := range []core.QueueEvent{
			{Kind: "change", Change: &core.QueueChange{QueueKey: key, RequestID: "enqueue", Action: "add",
				AfterRunID: "earlier-run", Request: &queued}, Policy: &core.QueuePolicy{AfterRunID: "earlier-run"}},
			{Kind: "progress", Progress: &core.QueueProgress{ItemID: queued.RequestID, State: "submitting"}},
			{Kind: "progress", Progress: &core.QueueProgress{ItemID: queued.RequestID, State: "admitted", RunID: bad.ID, Sequence: 1}},
			{Kind: "change", Change: &core.QueueChange{QueueKey: key, RequestID: "enqueue-intact", ExpectedRevision: 3, Action: "add",
				AfterRunID: "earlier-run", Request: &intact}},
			{Kind: "progress", Progress: &core.QueueProgress{ItemID: intact.RequestID, State: "submitting"}},
			{Kind: "progress", Progress: &core.QueueProgress{ItemID: intact.RequestID, State: "admitted", RunID: "intact-run", Sequence: 1}},
		} {
			event.Version, event.Revision, event.Time, event.Key = 1, uint64(i+1), time.Now().UTC(), key
			line, err := json.Marshal(event)
			if err != nil {
				t.Fatal(err)
			}
			journal = append(append(journal, line...), '\n')
		}
		if err := os.MkdirAll(filepath.Join(directory, "queues"), 0700); err != nil {
			t.Fatal(err)
		}
		name := sha256.Sum256([]byte(key.Workspace + "\x00" + string(key.SessionID)))
		if err := os.WriteFile(filepath.Join(directory, "queues", hex.EncodeToString(name[:])+".jsonl"), journal, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for path, original := range originals {
		if err := os.WriteFile(path, original, 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for path, original := range originals {
			after, err := os.ReadFile(path)
			if errors.Is(err, os.ErrNotExist) {
				after, err = os.ReadFile(filepath.Join(directory, "recovery", "preserved", filepath.Base(filepath.Dir(path)), filepath.Base(path)))
			}
			if err != nil || !bytes.Equal(after, original) {
				t.Errorf("quarantine changed original bytes at %s: %v", path, err)
			}
		}
	})
	store, token := fixtureAuthority(t)
	backend := &capabilityBackend{}
	engine, err := activefixture.New(t, t.Context(), core.Config{Directory: directory, Control: store,
		Credentials: capabilityCredentials{}, Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	f := &capabilityFixture{engine: engine, store: store, operator: token}
	f.host = httptest.NewServer((&server.Server{Engine: engine, Control: store}).Handler())
	t.Cleanup(f.host.Close)
	return f, backend, a, b, goodRequest
}
