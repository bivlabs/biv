package server_test

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestSlashIsRefusedAsAWorkspaceWithItsCode(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	data := f.call(t, f.operator, "POST", "/v1/runs", scopedRequest("/", "broad"), http.StatusConflict)
	var body struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(data, &body); err != nil || body.Code != "workspace_too_broad" {
		t.Fatalf("the refusal was %s", data)
	}
}
