package server_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/base32"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestMemoryApplicabilityHTTPPreservesOwnerSessionWireAndReceiptContracts(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	backend := &capabilityBackend{}
	f := newCapabilityFixture(t, backend)
	register := func(id, scope string, grants ...string) control.Issued {
		t.Helper()
		var issued control.Issued
		body := f.call(t, f.operator, "POST", "/v1/client-sessions", control.Registration{RequestID: id, ClientName: id,
			Workspaces: []string{scope}, Grants: grants, ExpiresAt: time.Now().Add(time.Hour)}, 201)
		if err := json.Unmarshal(body, &issued); err != nil {
			t.Fatal(err)
		}
		return issued
	}
	all := []string{"read", "submit", "control", "memory.user.read", "memory.user.write", "memory.workspace.read", "memory.workspace.write"}
	owner := register("owner", "/", all...)
	readOnly := register("reader", "/", "read", "memory.user.read", "memory.workspace.read")
	noSources := register("no-sources", "/", "read", "control", "memory.user.read", "memory.user.write")
	noRead := register("no-read", "/", "control", "memory.user.read", "memory.user.write")
	noUser := register("no-user", "/", "read", "control", "memory.workspace.read", "memory.workspace.write")
	workspace := canonicalTestWorkspace(t)
	agent := register("agent", workspace, all...)
	request := scopedRequest(workspace, "manager")
	request.MemoryScope = "user"
	manager := f.submit(t, owner.Token, request)
	waitCapabilityRun(t, f.engine, manager.ID)
	path := "/v1/memory/applicability?workspace=" + url.QueryEscape(workspace) + "&session_id=" + string(manager.SessionID)
	wantCode := func(body []byte, want string) {
		t.Helper()
		var result struct{ Code string }
		if err := json.Unmarshal(body, &result); err != nil || result.Code != "memory_applicability_"+want {
			t.Fatalf("wrong error %s: %s %v", want, body, err)
		}
	}
	f.call(t, "", "GET", path, nil, 401)
	for _, token := range []string{f.operator, agent.Token, noRead.Token, noUser.Token} {
		wantCode(f.call(t, token, "GET", path, nil, 403), "forbidden")
	}
	wantCode(f.call(t, owner.Token, "GET", strings.Replace(path, string(manager.SessionID), "absent", 1), nil, 404), "session_not_found")
	for _, suffix := range []string{"&limit=0", "&limit=201", "&limit=NaN", "&approved=true", "&id=bad", "&cursor=", "&session_id=twice", "&local_revision=1"} {
		wantCode(f.call(t, owner.Token, "GET", path+suffix, nil, 400), "invalid")
	}
	seed := func(id string) {
		t.Helper()
		project := canonicalTestWorkspace(t)
		input := scopedRequest(project, id)
		input.MemoryScope, input.Prompt, input.OwnerInput = "workspace", "The owner prefers concise replies.", &core.OwnerInput{}
		run := f.submit(t, owner.Token, input)
		waitCapabilityRun(t, f.engine, run.ID)
		_, events, _, err := f.engine.Snapshot(run.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range events {
			if event.Message == nil || event.Message.Role != provider.User {
				continue
			}
			data, err := json.Marshal(event)
			if err != nil {
				t.Fatal(err)
			}
			hash := sha256.Sum256([]byte(id))
			identity := strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(hash[:]))
			meta := &memory.Metadata{V: 1, Type: "preference", UID: "m-" + identity[:20], Project: "p-" + identity[:16],
				Kind: "inferred", State: "held", Reason: "Original direct input", Presumption: &memory.Presumption{Sessions: []string{string(run.SessionID)}},
				Sources: []memory.Source{{Workspace: project, RunID: string(run.ID), Sequence: event.Sequence, SHA256: fmt.Sprintf("%x", sha256.Sum256(data)),
					Quote: input.Prompt, End: len([]rune(input.Prompt)), Speaker: "owner"}}}
			if _, err := f.engine.Memory.Apply(t.Context(), memory.Change{Key: memory.Key{Scope: "workspace", Workspace: project, ID: "preference-replies"},
				RequestID: id, Content: input.Prompt, Metadata: meta}, memory.Origin{Kind: "memory_policy", RunID: "extract-" + id}); err != nil {
				t.Fatal(err)
			}
			return
		}
		t.Fatal("source fixture lost original owner input")
	}
	seed("alpha")
	seed("bravo")
	list := func(token string) core.MemoryApplicabilityList {
		t.Helper()
		var result core.MemoryApplicabilityList
		if err := json.Unmarshal(f.call(t, token, "GET", path, nil, 200), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	calls := backend.calls.Load()
	pending := list(owner.Token)
	if pending.Version != 1 || len(pending.Items) != 1 || pending.Items[0].Text != "The owner prefers concise replies." || pending.Items[0].State != "pending" {
		t.Fatalf("bad preview: %+v", pending)
	}
	if hidden := list(noSources.Token); len(hidden.Items) != 0 {
		t.Fatalf("unreadable candidate leaked: %+v", hidden)
	}
	read := list(readOnly.Token)
	if len(read.Items) != 1 || read.Items[0].Token != "" || len(read.Items[0].AllowedActions) != 0 {
		t.Fatalf("read-only client got mutation: %+v", read)
	}
	item := pending.Items[0]
	change := core.MemoryApplicabilityChange{Version: 1, ControlKey: memory.ControlKey{Workspace: workspace, SessionID: string(manager.SessionID)},
		ID: item.ID, ExpectedRevision: item.Revision, Digest: item.Digest, Token: item.Token, Action: "confirm", RequestID: "approve", OwnerInput: &struct{}{}}
	for _, token := range []string{f.operator, agent.Token, noRead.Token, noUser.Token, readOnly.Token} {
		wantCode(f.call(t, token, "POST", "/v1/memory/applicability", change, 403), "forbidden")
	}
	encoded, err := json.Marshal(change)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	for key := range fields {
		copy := map[string]json.RawMessage{}
		for k, value := range fields {
			copy[k] = value
		}
		delete(copy, key)
		wantCode(f.call(t, owner.Token, "POST", "/v1/memory/applicability", copy, 400), "invalid")
		copy[key] = json.RawMessage("null")
		wantCode(f.call(t, owner.Token, "POST", "/v1/memory/applicability", copy, 400), "invalid")
	}
	for _, extra := range []string{",\"owner_input\":{}", ",\"version\":1", ",\"approved\":true"} {
		raw := json.RawMessage(string(encoded[:len(encoded)-1]) + extra + "}")
		wantCode(f.call(t, owner.Token, "POST", "/v1/memory/applicability", raw, 400), "invalid")
	}
	badOwner := bytes.Replace(encoded, []byte("\"owner_input\":{}"), []byte("\"owner_input\":{\"approved\":true}"), 1)
	wantCode(f.call(t, owner.Token, "POST", "/v1/memory/applicability", json.RawMessage(badOwner), 400), "invalid")
	first := f.call(t, owner.Token, "POST", "/v1/memory/applicability", change, 200)
	var receipt core.MemoryApplicabilityReceipt
	if err := json.Unmarshal(first, &receipt); err != nil || receipt.State != "active" || receipt.Revision == 0 {
		t.Fatalf("bad receipt: %s %v", first, err)
	}
	for _, text := range []string{item.Token, item.Text, "project_count", "evidence", "basis"} {
		if bytes.Contains(first, []byte(text)) {
			t.Fatalf("receipt leaked %s", text)
		}
	}
	wantCode(f.call(t, noSources.Token, "POST", "/v1/memory/applicability", change, 403), "forbidden")
	opaque := list(noSources.Token)
	if len(opaque.Items) != 1 || opaque.Items[0].Text != "" || opaque.Items[0].ProjectCount != 0 || opaque.Items[0].Basis != "" ||
		!slices.Equal(opaque.Items[0].AllowedActions, []string{"withdraw"}) {
		t.Fatalf("opaque withdrawal changed contract: %+v", opaque)
	}
	withdraw := change
	withdraw.Token, withdraw.Digest, withdraw.ExpectedRevision = opaque.Items[0].Token, opaque.Items[0].Digest, opaque.Items[0].Revision
	withdraw.Action, withdraw.RequestID = "withdraw", "withdraw"
	f.call(t, noSources.Token, "POST", "/v1/memory/applicability", withdraw, 200)
	if replay := f.call(t, owner.Token, "POST", "/v1/memory/applicability", change, 200); !bytes.Equal(replay, first) {
		t.Fatalf("old receipt changed: %s / %s", first, replay)
	}
	if got := list(owner.Token); got.Items[0].State != "withdrawn" || len(got.Items[0].AllowedActions) != 0 {
		t.Fatalf("replay reactivated current state: %+v", got)
	}
	if backend.calls.Load() != calls {
		t.Fatal("memory management called a model")
	}
}
