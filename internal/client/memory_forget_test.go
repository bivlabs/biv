package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

var (
	stagingHost = protocol.MemoryKey{Scope: "workspace", Workspace: memoryWorkspace, ID: "fact-staging-host"}
	tabsPref    = protocol.MemoryKey{Scope: "user", ID: "preference-tabs"}
)

type forgetEngine struct {
	t        *testing.T
	records  map[protocol.MemoryKey]map[string]any
	applied  map[string][]byte
	receipts map[string][]byte
	forgets  []protocol.MemoryForgetRequest
	scopes   []protocol.MemoryErasureRequest
	confirms []string
	token    string
	blocked  []string
}

func forgetEntry(key protocol.MemoryKey, revision uint64, kind, content string, retracted, forgotten bool) map[string]any {
	entry := map[string]any{"scope": key.Scope, "id": key.ID, "revision": revision, "content": content, "retracted": retracted,
		"origin": map[string]any{"kind": "owner"}, "updated_at": "2026-11-18T10:00:00Z",
		"metadata": map[string]any{"v": 1, "type": kind, "uid": "m-1", "kind": "explicit", "state": "active", "reason": "kept",
			"forgotten": forgotten, "sources": []map[string]any{{"workspace": memoryWorkspace, "run_id": "R1", "sequence": 1,
				"sha256": digest64, "quote": "drafts", "start": 0, "end": 6, "speaker": "owner"}}}}
	if key.Workspace != "" {
		entry["workspace"] = key.Workspace
	}
	return entry
}

func (f *forgetEngine) handle(w http.ResponseWriter, r *http.Request, body []byte) bool {
	send := func(status int, value any) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(value)
	}
	switch {
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/memory/"):
		query := r.URL.Query()
		key := protocol.MemoryKey{Scope: query.Get("scope"), Workspace: query.Get("workspace"), ID: strings.TrimPrefix(r.URL.Path, "/v1/memory/")}
		if entry, ok := f.records[key]; ok {
			send(http.StatusOK, entry)
		} else {
			send(http.StatusNotFound, map[string]string{"error": "memory note not found"})
		}
	case r.URL.Path == "/v1/memory/forget":
		var request protocol.MemoryForgetRequest
		if err := json.Unmarshal(body, &request); err != nil {
			f.t.Fatal(err)
		}
		f.forgets = append(f.forgets, request)
		if response, ok := f.applied[request.RequestID]; ok {
			_, _ = w.Write(response)
			return true
		}
		var entry map[string]any
		if source := request.Source; source != nil {
			name := fmt.Sprintf("forget-%s-%d-%d-%d", strings.ToLower(source.RunID), source.Sequence, source.Start, source.End)
			entry = forgetEntry(protocol.MemoryKey{Scope: "workspace", Workspace: request.Workspace, ID: name}, 1, protocol.MemoryMarkType, "", true, true)
		} else {
			key := protocol.MemoryKey{Scope: request.Scope, Workspace: request.Workspace, ID: request.ID}
			current := f.records[key]
			if current["revision"] != request.ExpectedRevision {
				send(http.StatusConflict, map[string]string{"error": "memory conflict: current revision differs"})
				return true
			}
			content := ""
			if request.Restore {
				content = "Tabs are preferred."
			}
			entry = forgetEntry(key, request.ExpectedRevision+1, "fact", content, !request.Restore, !request.Restore)
			f.records[key] = entry
		}
		response := map[string]any{"entry": entry, "future": true}
		if request.NotifyRunID != "" {
			response["notice"] = map[string]any{"run_id": request.NotifyRunID, "request_id": "notice-1", "sequence": 9}
		}
		f.applied[request.RequestID], _ = json.Marshal(response)
		_, _ = w.Write(f.applied[request.RequestID])
	case r.URL.Path == "/v1/memory/erasures":
		var request protocol.MemoryErasureRequest
		if err := json.Unmarshal(body, &request); err != nil {
			f.t.Fatal(err)
		}
		if request.Token == "" {
			f.scopes = append(f.scopes, request)
			f.token = fmt.Sprintf("tok-%d", len(f.scopes))
			records := []map[string]any{}
			for _, key := range request.Records {
				records = append(records, map[string]any{"scope": key.Scope, "workspace": key.Workspace, "id": key.ID, "type": "fact", "revisions": []uint64{41, 42}})
			}
			send(http.StatusOK, map[string]any{"records": records, "events": []map[string]any{{"run_id": "R1", "sequence": 1, "kind": "message",
				"sha256": digest64, "source": true, "fields": []map[string]any{{"path": "/message/content", "start": 0, "end": 6}}}},
				"blocked_by": f.blocked, "sha256": fmt.Sprintf("%064x", len(f.scopes)), "token": f.token, "expires_at": "2026-11-18T14:10:00Z"})
			return true
		}
		f.confirms = append(f.confirms, string(body))
		if receipt, ok := f.receipts[request.RequestID]; ok {
			_, _ = w.Write(receipt)
			return true
		}
		if request.Token != f.token || len(f.blocked) > 0 || request.OwnerInput == nil {
			send(http.StatusConflict, map[string]string{"error": "the erasure scope changed"})
			return true
		}
		erased := forgetEntry(request.Records[0], 43, "fact", "", true, false)
		erased["erased"] = true
		f.receipts[request.RequestID], _ = json.Marshal(map[string]any{"erasure": request.RequestID, "records": []any{erased}, "events": 12, "resealed": 1})
		_, _ = w.Write(f.receipts[request.RequestID])
	default:
		return false
	}
	return true
}

func newForgetCore(t *testing.T, reply string, owner bool) (*memoryCore, *forgetEngine, *Client) {
	t.Helper()
	core, c := newMemoryCore(t)
	prompt := map[string]any{"kind": "message", "message": map[string]any{"role": "user", "content": "다음 주까지 라는 말은 잊어"}}
	if owner {
		prompt["owner"] = map[string]any{}
	}
	core.addRun("R2", "S1", 2, "completed", []map[string]any{prompt,
		{"kind": "message", "message": map[string]any{"role": "assistant", "content": reply}}})
	core.addRun("R3", "S1", 3, "running", []map[string]any{
		{"kind": "message", "message": map[string]any{"role": "user", "content": "다음 일"}, "owner": map[string]any{}}})
	engine := &forgetEngine{t: t, applied: map[string][]byte{}, receipts: map[string][]byte{}, records: map[protocol.MemoryKey]map[string]any{
		stagingHost: forgetEntry(stagingHost, 41, "fact", "The staging host is 10.0.3.7.", false, false),
		tabsPref:    forgetEntry(tabsPref, 7, "preference", "", true, true),
	}}
	core.handle = engine.handle
	return core, engine, c
}

func memoryReply(requests string) string {
	return "잊었습니다. 되돌리려면 \"다시 기억해\"라고 하시면 됩니다.\n\n" + protocol.MemoryRequestFence + "\n" +
		`{"version":1,"requests":[` + requests + `]}` + "\n```"
}

func TestApplyMemoryRequestsResolvesNamesAndQuotesAndRetriesIdempotently(t *testing.T) {
	_, engine, c := newForgetCore(t, memoryReply(
		`{"op":"forget","scope":"workspace","name":"fact-staging-host"},`+
			`{"op":"restore","scope":"user","name":"preference-tabs"},`+
			`{"op":"forget","quote":"다음 주까지"},`+
			`{"op":"forget","quote":"라는 말은"},`+
			`{"op":"forget","quote":"지"},`+
			`{"op":"forget","quote":"없는 말"},`+
			`{"op":"forget","scope":"workspace","name":"fact-missing"},`+
			`{"op":"restore","quote":"다음 주까지"}`), true)
	result, err := c.ApplyMemoryRequests(t.Context(), memoryWorkspace, "R2")
	if err != nil {
		t.Fatal(err)
	}
	if result.Retracted != 3 || result.Restored != 1 || result.Line() != "memory retracted 3 · restored 1" || len(result.Erasures) != 0 {
		t.Fatalf("result: %+v", result)
	}
	wantSkipped := []string{
		`forget "지": the words appear 3 times in the user's messages; quote more of them`,
		`forget "없는 말": the words are not in the user's messages of this session`,
		"forget workspace fact-missing: no record of that name",
		`restore "다음 주까지": a quote is only for forgetting words not recorded yet`,
	}
	if !slices.Equal(result.Skipped, wantSkipped) {
		t.Fatalf("skipped:\n%q\nwant\n%q", result.Skipped, wantSkipped)
	}
	if len(engine.forgets) != 4 {
		t.Fatalf("forget requests: %+v", engine.forgets)
	}
	named, restored, earlier, current := engine.forgets[0], engine.forgets[1], engine.forgets[2], engine.forgets[3]
	if named.ID != "fact-staging-host" || named.Workspace != memoryWorkspace || named.ExpectedRevision != 41 || named.Restore ||
		restored.ID != "preference-tabs" || restored.Scope != "user" || restored.ExpectedRevision != 7 || !restored.Restore {
		t.Fatalf("named requests did not carry the current revision: %+v %+v", named, restored)
	}
	if *earlier.Source != (protocol.MemoryForgetSource{RunID: "R1", Sequence: 4, Start: 4, End: 10}) ||
		*current.Source != (protocol.MemoryForgetSource{RunID: "R2", Sequence: 1, Start: 7, End: 12}) ||
		earlier.Scope != "workspace" || earlier.Workspace != memoryWorkspace {
		t.Fatalf("quotes resolved to %+v and %+v", earlier.Source, current.Source)
	}
	for i, request := range engine.forgets {
		if request.NotifyRunID != "R3" || !strings.HasSuffix(request.RequestID, fmt.Sprintf("-%d", i)) || !strings.HasPrefix(request.RequestID, "memory-") {
			t.Fatalf("request %d: notify %q, ID %q", i, request.NotifyRunID, request.RequestID)
		}
	}

	again, err := c.ApplyMemoryRequests(t.Context(), memoryWorkspace, "R2")
	if err != nil || again.Line() != result.Line() || !slices.Equal(again.Skipped, result.Skipped) || len(engine.forgets) != 8 {
		t.Fatalf("retry: %+v %v (%d requests)", again, err, len(engine.forgets))
	}
	for i := range 4 {
		if engine.forgets[4+i].RequestID != engine.forgets[i].RequestID {
			t.Fatalf("retry %d used another request ID: %q, first %q", i, engine.forgets[4+i].RequestID, engine.forgets[i].RequestID)
		}
	}
	if engine.records[stagingHost]["revision"] != uint64(42) || len(engine.applied) != 4 {
		t.Fatalf("the retry changed memory again: %v, %d applied", engine.records[stagingHost]["revision"], len(engine.applied))
	}
}

func TestApplyMemoryRequestsActsOnlyOnAnOwnerTurnsBlock(t *testing.T) {
	block := memoryReply(`{"op":"forget","scope":"workspace","name":"fact-staging-host"}`)
	_, engine, c := newForgetCore(t, block, false)
	result, err := c.ApplyMemoryRequests(t.Context(), memoryWorkspace, "R2")
	if err != nil || result.Line() != "" || result.Skipped != nil || len(engine.forgets) != 0 {
		t.Fatalf("a turn without owner_input acted: %+v %v %+v", result, err, engine.forgets)
	}

	_, engine, c = newForgetCore(t, "잊을 것이 없습니다.", true)
	if result, err := c.ApplyMemoryRequests(t.Context(), memoryWorkspace, "R2"); err != nil || result.Line() != "" || len(engine.forgets) != 0 {
		t.Fatalf("a reply without the block acted: %+v %v", result, err)
	}

	_, engine, c = newForgetCore(t, "잊었습니다.\n"+protocol.MemoryRequestFence+"\n{\"version\":1,\"requests\":[{\"op\":\"drop\"}]}\n```", true)
	if _, err := c.ApplyMemoryRequests(t.Context(), memoryWorkspace, "R2"); !errors.Is(err, protocol.ErrInvalid) || len(engine.forgets) != 0 {
		t.Fatalf("a malformed block: %v", err)
	}
}

func TestEraseIsPendingUntilConfirmedAndAsksAgainWhenTheScopeChanges(t *testing.T) {
	core, engine, c := newForgetCore(t, memoryReply(
		`{"op":"erase","scope":"workspace","name":"fact-staging-host"},`+
			`{"op":"erase","quote":"다음 주까지"},`+
			`{"op":"erase","scope":"workspace","name":"fact-staging-host"}`), true)
	core.run("R3")["state"] = "completed"
	result, err := c.ApplyMemoryRequests(t.Context(), memoryWorkspace, "R2")
	if err != nil {
		t.Fatal(err)
	}
	if result.Retracted != 1 || len(result.Erasures) != 1 || len(engine.confirms) != 0 || len(engine.scopes) != 1 ||
		!slices.Equal(engine.scopes[0].Records, []protocol.MemoryKey{stagingHost}) || engine.scopes[0].Token != "" ||
		!slices.Equal(result.Skipped, []string{`erase "다음 주까지": words not recorded yet cannot be erased; they were forgotten instead`}) {
		t.Fatalf("erase result: %+v, scopes %+v", result, engine.scopes)
	}
	if len(engine.forgets) != 1 || engine.forgets[0].Source == nil || engine.forgets[0].NotifyRunID != "" {
		t.Fatalf("the quoted words were not marked, or a finished run was notified: %+v", engine.forgets)
	}
	scope := result.Erasures[0]
	if scope.Token != "tok-1" || len(scope.Events) != 1 || !slices.Equal(scope.Keys(), []protocol.MemoryKey{stagingHost}) {
		t.Fatalf("pending scope: %+v", scope)
	}

	engine.token = "changed"
	_, err = c.ConfirmErase(t.Context(), memoryWorkspace, scope, protocol.OwnerInput{})
	var refused *HTTPError
	if !errors.Is(err, ErrErasureChanged) || !errors.As(err, &refused) || refused.Status != http.StatusConflict {
		t.Fatalf("changed scope: %v", err)
	}
	fresh, err := c.EraseScope(t.Context(), memoryWorkspace, scope.Keys())
	if err != nil || fresh.Token != "tok-2" || fresh.SHA256 == scope.SHA256 {
		t.Fatalf("fresh scope: %+v %v", fresh, err)
	}
	receipt, err := c.ConfirmErase(t.Context(), memoryWorkspace, fresh, protocol.OwnerInput{})
	if err != nil || receipt.Erasure != "erase-"+fresh.SHA256 || receipt.Events != 12 || !receipt.Records[0].Erased {
		t.Fatalf("receipt: %+v %v", receipt, err)
	}
	last := engine.confirms[len(engine.confirms)-1]
	if !strings.Contains(last, `"token":"tok-2"`) || !strings.Contains(last, `"owner_input":{}`) || !strings.Contains(last, `"request_id":"`+receipt.Erasure+`"`) {
		t.Fatalf("confirmation body: %s", last)
	}
	retried, err := c.ConfirmErase(t.Context(), memoryWorkspace, fresh, protocol.OwnerInput{})
	if err != nil || retried.Erasure != receipt.Erasure {
		t.Fatalf("a retried confirmation: %+v %v", retried, err)
	}

	engine.blocked = []string{"R3"}
	blocked, err := c.EraseScope(t.Context(), memoryWorkspace, []protocol.MemoryKey{{Scope: "workspace", ID: "fact-staging-host"}})
	if err != nil || !slices.Equal(blocked.BlockedBy, []string{"R3"}) {
		t.Fatalf("blocked scope: %+v %v", blocked, err)
	}
	if _, err := c.ConfirmErase(t.Context(), memoryWorkspace, blocked, protocol.OwnerInput{}); !errors.Is(err, ErrErasureChanged) {
		t.Fatalf("a blocked confirmation: %v", err)
	}
	other := protocol.MemoryKey{Scope: "workspace", Workspace: "/elsewhere", ID: "fact-staging-host"}
	if _, err := c.EraseScope(t.Context(), memoryWorkspace, []protocol.MemoryKey{other}); !errors.Is(err, protocol.ErrInvalid) {
		t.Fatalf("a record of another workspace: %v", err)
	}
}
