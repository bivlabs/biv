package server_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
)

func TestProposalInboxIsScopedToTheWorkspaceAndSourceAuthority(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	a, b := canonicalTestWorkspace(t), canonicalTestWorkspace(t)
	clientA := f.register(t, a, "read", "control")
	clientB := f.register(t, b, "read", "control")
	data := f.call(t, f.operator, http.MethodPost, "/v1/client-sessions", control.Registration{RequestID: "register-reader",
		ClientName: "reader", Workspaces: []string{b}, Grants: []string{"read"},
		ExpiresAt: time.Now().UTC().Add(time.Hour)}, http.StatusCreated)
	var readerB control.Issued
	if err := json.Unmarshal(data, &readerB); err != nil {
		t.Fatal(err)
	}
	for i, workspace := range []string{a, b} {
		record, err := f.engine.Intents.Apply(t.Context(), intents.Change{ID: fmt.Sprintf("intent-%d", i), Workspace: workspace,
			RequestID: fmt.Sprintf("create-%d", i), Document: json.RawMessage(`{"version":1,"original":{"text":"Bounded"},"caller":{"kind":"human"}}`)})
		if err != nil {
			t.Fatal(err)
		}
		reference := record.Reference()
		input := scopedRequest(workspace, fmt.Sprintf("inbox-%d", i))
		input.Intent = &reference
		run, err := f.engine.Submit(t.Context(), input)
		if err != nil {
			t.Fatal(err)
		}
		waitCapabilityRun(t, f.engine, run.ID)
		_, events, _, err := f.engine.Snapshot(run.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		index := slices.IndexFunc(events, func(e core.Event) bool {
			return e.Message != nil && e.Message.Role == provider.Assistant
		})
		if index < 0 {
			t.Fatal("fixture produced no assistant event")
		}
		source, err := json.Marshal(events[index])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.engine.RecordProposals(t.Context(), run.ID, core.ProposalReport{RequestID: "report",
			Intent: reference, SourceSequence: events[index].Sequence, SourceSHA256: fmt.Sprintf("%x", sha256.Sum256(source)),
			Items: []core.Proposal{{ID: "later", Title: "Idea in " + workspace, Detail: "Later.", Rationale: "Outside."},
				{ID: "again", Title: "Idea in " + workspace, Detail: "Again.", Rationale: "Outside."}}}); err != nil {
			t.Fatal(err)
		}
	}
	var info server.RuntimeInfo
	if err := json.Unmarshal(f.call(t, "", http.MethodGet, "/v1/capabilities", nil, http.StatusOK), &info); err != nil ||
		!slices.Contains(info.Features, server.ProposalInboxFeature) {
		t.Fatalf("proposal inbox feature not advertised: %+v %v", info, err)
	}
	inbox := func(token, workspace string, want int) core.ProposalInbox {
		var result core.ProposalInbox
		data := f.call(t, token, http.MethodGet, "/v1/proposals?workspace="+url.QueryEscape(workspace), nil, want)
		if want == http.StatusOK {
			if err := json.Unmarshal(data, &result); err != nil || len(result.Entries) != 1 {
				t.Fatalf("inbox did not list its workspace's entry: %s %v", data, err)
			}
		}
		return result
	}
	entryB := inbox(clientB.Token, b, http.StatusOK).Entries[0]
	keyB := entryB.Key
	inbox(clientA.Token, a, http.StatusOK)
	inbox(clientA.Token, b, http.StatusForbidden)
	inbox(f.operator, a, http.StatusOK)
	move := core.ProposalStateChange{Workspace: b, Key: keyB, From: core.ProposalRecorded,
		To: core.ProposalInReport, RequestID: "move"}
	f.call(t, clientA.Token, http.MethodPost, "/v1/proposals/state", move, http.StatusForbidden)
	f.call(t, readerB.Token, http.MethodPost, "/v1/proposals/state", move, http.StatusForbidden)
	elsewhere := move
	elsewhere.Workspace = a
	f.call(t, clientA.Token, http.MethodPost, "/v1/proposals/state", elsewhere, http.StatusNotFound)
	var receipt core.ProposalStateReceipt
	data = f.call(t, clientB.Token, http.MethodPost, "/v1/proposals/state", move, http.StatusCreated)
	if err := json.Unmarshal(data, &receipt); err != nil || receipt.Revision != 1 || receipt.Key != keyB {
		t.Fatalf("state change receipt: %s %v", data, err)
	}
	if state := inbox(clientB.Token, b, http.StatusOK).Entries[0].State; state != core.ProposalInReport {
		t.Fatalf("state change not visible: %s", state)
	}
	second := entryB.Sources[1]
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%d\x00%s", second.RunID, second.Sequence, second.ItemID)))
	former := core.ProposalStateChange{Workspace: b, Key: fmt.Sprintf("p%x", sum[:12]), From: core.ProposalInReport,
		To: core.ProposalChosen, RequestID: "former"}
	if data := f.call(t, clientB.Token, http.MethodPost, "/v1/proposals/state", former, http.StatusConflict); !strings.Contains(string(data), keyB) {
		t.Fatalf("former key conflict does not name the current key: %s", data)
	}
	if state := inbox(clientB.Token, b, http.StatusOK).Entries[0].State; state != core.ProposalInReport {
		t.Fatalf("a former key changed the entry: %s", state)
	}
}
