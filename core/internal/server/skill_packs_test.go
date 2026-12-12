package server_test

import (
	"encoding/json"
	"net/url"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/skills"
)

func TestSkillPacksHTTPIsOperatorOnlyListsEverywhereAndIsAdvertised(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	f.engine.Skills.UserRoot = canonicalTestWorkspace(t)
	workspace, pack := canonicalTestWorkspace(t), canonicalTestWorkspace(t)
	skillFixture(t, pack, "code-craft", "---\nname: \"code-craft\"\ndescription: \"Pick when writing code\"\n---\nbody")
	client := f.register(t, workspace, "read", "control", "submit")
	add := map[string]string{"action": "add", "path": pack}
	for _, token := range []string{"", client.Token} {
		status := 403
		if token == "" {
			status = 401
		}
		f.call(t, token, "GET", "/v1/skills/packs", nil, status)
		f.call(t, token, "POST", "/v1/skills/packs", add, status)
	}
	f.call(t, f.operator, "POST", "/v1/skills/packs", map[string]string{"action": "rename", "path": pack}, 400)
	var packs struct {
		Packs []string `json:"packs"`
	}
	if err := json.Unmarshal(f.call(t, f.operator, "POST", "/v1/skills/packs", add, 200), &packs); err != nil ||
		!slices.Equal(packs.Packs, []string{pack}) {
		t.Fatalf("pack not registered: %+v %v", packs, err)
	}
	if err := json.Unmarshal(f.call(t, f.operator, "GET", "/v1/skills/packs", nil, 200), &packs); err != nil ||
		!slices.Equal(packs.Packs, []string{pack}) {
		t.Fatalf("pack not listed: %+v %v", packs, err)
	}
	query := "?workspace=" + url.QueryEscape(workspace)
	var listed []skills.Descriptor
	if err := json.Unmarshal(f.call(t, client.Token, "GET", "/v1/skills"+query+"&scope=pack", nil, 200), &listed); err != nil ||
		len(listed) != 1 || listed[0].Scope != "pack" || !listed[0].Available {
		t.Fatalf("pack skill not listed: %+v %v", listed, err)
	}
	ref, _ := json.Marshal([]skills.Ref{{Scope: "pack", ID: "code-craft", SHA256: listed[0].SHA256}})
	var report skills.CheckReport
	if err := json.Unmarshal(f.call(t, client.Token, "GET", "/v1/skills/check"+query+"&selected="+url.QueryEscape(string(ref)), nil, 200), &report); err != nil ||
		len(report.SelectionChecks) != 1 || report.SelectionChecks[0].Status != "match" {
		t.Fatalf("pack check: %+v %v", report, err)
	}
	f.call(t, client.Token, "GET", "/v1/skills/pack/code-craft"+query, nil, 200)
	f.call(t, f.operator, "POST", "/v1/skills/packs", map[string]string{"action": "remove", "path": pack}, 200)
	f.call(t, f.operator, "POST", "/v1/skills/packs", map[string]string{"action": "remove", "path": pack}, 404)
	var runtime server.RuntimeInfo
	if err := json.Unmarshal(f.call(t, "", "GET", "/v1/capabilities", nil, 200), &runtime); err != nil ||
		!slices.Contains(runtime.Features, server.SkillsPackFeature) || server.SkillsPackFeature != "runtime.skills-pack.v1" {
		t.Fatalf("skills pack feature missing: %v %v", runtime.Features, err)
	}
}
