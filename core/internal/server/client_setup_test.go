package server_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/skills"
)

func TestSetupCapabilitiesSplitTaskAndManagementAuthority(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	var health server.RuntimeInfo
	if err := json.Unmarshal(f.call(t, "", http.MethodGet, "/v1/health", nil, http.StatusOK), &health); err != nil ||
		!slices.Contains(health.Features, server.ClientSetupFeature) ||
		!slices.Contains(health.Features, server.FolderSkillConsentFeature) {
		t.Fatalf("features: %+v %v", health.Features, err)
	}
	var issued control.SetupResult
	if err := json.Unmarshal(f.call(t, f.operator, http.MethodPost, "/v1/client-sessions/setup",
		map[string]string{"client_name": "biv"}, http.StatusOK), &issued); err != nil || issued.Status != control.SetupCreated {
		t.Fatalf("setup: %v %v", issued, err)
	}
	task, management := issued.Task.Token, issued.Management.Token
	f.call(t, management, http.MethodGet, "/v1/skills/packs", nil, http.StatusOK)
	f.call(t, management, http.MethodGet, "/v1/auth/claude-code", nil, http.StatusNotFound)
	for _, denied := range []struct{ method, path string }{
		{http.MethodPost, "/v1/client-sessions"}, {http.MethodPost, "/v1/client-sessions/setup"},
		{http.MethodPost, "/v1/shutdown"}, {http.MethodDelete, "/v1/client-sessions/" + issued.Task.Client.ID},
	} {
		f.call(t, management, denied.method, denied.path, map[string]string{"client_name": "biv"}, http.StatusForbidden)
	}
	if f.stopped.Load() {
		t.Fatal("a management capability stopped the runtime")
	}
	login := func(token string) int {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, f.host.URL+"/v1/auth/logins/unknown", nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Authorization", "Bearer "+token)
		response, err := f.host.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		if err := response.Body.Close(); err != nil {
			t.Fatal(err)
		}
		return response.StatusCode
	}
	if code := login(management); code == http.StatusForbidden {
		t.Fatal("the login routes refused the management capability")
	}
	if code := login(task); code != http.StatusForbidden {
		t.Fatalf("the login routes accepted the task capability: %d", code)
	}
	f.call(t, task, http.MethodGet, "/v1/skills/packs", nil, http.StatusForbidden)
	f.call(t, task, http.MethodGet, "/v1/runs", nil, http.StatusOK)
	exact := control.Registration{RequestID: "exact-manage", ClientName: "agent", Workspaces: []string{canonicalTestWorkspace(t)},
		Grants: []string{"read", control.ManageGrant}, ExpiresAt: time.Now().Add(time.Hour)}
	f.call(t, f.operator, http.MethodPost, "/v1/client-sessions", exact, http.StatusBadRequest)
}

func TestFolderSkillDecisionsFollowManagementAuthority(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	f.engine.Skills.UserRoot = t.TempDir()
	workspace, other := canonicalTestWorkspace(t), canonicalTestWorkspace(t)
	directory := filepath.Join(workspace, ".agents", "skills", "review")
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "SKILL.md"), []byte("review"), 0600); err != nil {
		t.Fatal(err)
	}
	var exact control.Issued
	if err := json.Unmarshal(f.call(t, f.operator, http.MethodPost, "/v1/client-sessions", control.Registration{
		RequestID: "exact", ClientName: "agent", Workspaces: []string{workspace}, Grants: []string{"read", "control"},
		ExpiresAt: time.Now().Add(time.Hour)}, http.StatusCreated), &exact); err != nil {
		t.Fatal(err)
	}
	var issued control.SetupResult
	if err := json.Unmarshal(f.call(t, f.operator, http.MethodPost, "/v1/client-sessions/setup",
		map[string]string{"client_name": "biv"}, http.StatusOK), &issued); err != nil {
		t.Fatal(err)
	}
	query := "/v1/skills/folders?workspace=" + url.QueryEscape(workspace)
	var status skills.FolderStatus
	if err := json.Unmarshal(f.call(t, exact.Token, http.MethodGet, query, nil, http.StatusOK), &status); err != nil ||
		status.Decision != skills.FolderUndecided || status.Count != 1 {
		t.Fatalf("exact client status: %+v %v", status, err)
	}
	f.call(t, exact.Token, http.MethodGet, "/v1/skills/folders?workspace="+url.QueryEscape(other), nil, http.StatusForbidden)
	decision := map[string]string{"workspace": workspace, "decision": skills.FolderAllowed}
	f.call(t, exact.Token, http.MethodPost, "/v1/skills/folders", decision, http.StatusForbidden)
	f.call(t, issued.Task.Token, http.MethodPost, "/v1/skills/folders", decision, http.StatusForbidden)
	listed := func() int {
		var entries []skills.Descriptor
		if err := json.Unmarshal(f.call(t, exact.Token, http.MethodGet, "/v1/skills?scope=workspace&workspace="+url.QueryEscape(workspace),
			nil, http.StatusOK), &entries); err != nil {
			t.Fatal(err)
		}
		return len(entries)
	}
	if listed() != 0 {
		t.Fatal("an undecided folder listed its skills")
	}
	if err := json.Unmarshal(f.call(t, issued.Management.Token, http.MethodPost, "/v1/skills/folders", decision, http.StatusOK), &status); err != nil ||
		status.Decision != skills.FolderAllowed {
		t.Fatalf("management decision: %+v %v", status, err)
	}
	if listed() != 1 {
		t.Fatal("an allowed folder did not list its skills")
	}
	decision["decision"] = skills.FolderDeclined
	f.call(t, f.operator, http.MethodPost, "/v1/skills/folders", decision, http.StatusOK)
	if listed() != 0 {
		t.Fatal("a declined folder listed its skills")
	}
}
