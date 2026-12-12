package server_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/server"
)

func TestEraseAndForgetOnlyFromTheOwnersClient(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	workspace := canonicalTestWorkspace(t)
	owner := f.register(t, "/", "read", "control", "memory.workspace.read", "memory.workspace.write")
	agent := f.register(t, workspace, "read", "control", "memory.workspace.read", "memory.workspace.write")
	key := memory.Key{Scope: "workspace", Workspace: workspace, ID: "fact-staging-host"}
	scope := core.EraseRequest{Records: []memory.Key{key}}
	confirm := core.EraseRequest{Records: scope.Records, Token: "1.00", RequestID: "erase-1", OwnerInput: &core.OwnerInput{}}
	unmarked := confirm
	unmarked.OwnerInput = nil

	f.call(t, agent.Token, http.MethodPost, "/v1/memory/erasures", scope, http.StatusForbidden)
	f.call(t, agent.Token, http.MethodPost, "/v1/memory/erasures", confirm, http.StatusForbidden)
	f.call(t, f.operator, http.MethodPost, "/v1/memory/erasures", confirm, http.StatusForbidden)
	f.call(t, f.operator, http.MethodPost, "/v1/memory/erasures", unmarked, http.StatusForbidden)
	f.call(t, owner.Token, http.MethodPost, "/v1/memory/erasures", unmarked, http.StatusBadRequest)
	f.call(t, f.operator, http.MethodPost, "/v1/memory/erasures", scope, http.StatusNotFound)
	f.call(t, owner.Token, http.MethodPost, "/v1/memory/erasures", scope, http.StatusNotFound)
	f.call(t, owner.Token, http.MethodPost, "/v1/memory/erasures", confirm, http.StatusNotFound)

	forget := core.ForgetRequest{Key: key, RequestID: "forget-1"}
	f.call(t, agent.Token, http.MethodPost, "/v1/memory/forget", forget, http.StatusForbidden)
	f.call(t, owner.Token, http.MethodPost, "/v1/memory/forget", forget, http.StatusNotFound)
	f.call(t, f.operator, http.MethodPost, "/v1/memory/forget", forget, http.StatusNotFound)

	var info server.RuntimeInfo
	if err := json.Unmarshal(f.call(t, "", http.MethodGet, "/v1/capabilities", nil, http.StatusOK), &info); err != nil ||
		!slices.Contains(info.Features, server.MemoryForgetFeature) {
		t.Fatalf("forget feature is not advertised: %+v %v", info.Features, err)
	}
}
