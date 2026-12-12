package server_test

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/bivlabs/biv/core/internal/skills"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func skillFixture(t *testing.T, root, id, body string) {
	t.Helper()
	directory := filepath.Join(root, id)
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "SKILL.md"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestSkillCatalogHTTPKeepsOperatorRootsAndReadScopesSeparate(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	f.engine.Skills.UserRoot = canonicalTestWorkspace(t)
	workspace, other, extra := canonicalTestWorkspace(t), canonicalTestWorkspace(t), canonicalTestWorkspace(t)
	client := f.register(t, workspace, "read", "control", "submit")
	query := "?workspace=" + url.QueryEscape(workspace)
	change := skills.ReloadRequest{Workspace: workspace, RequestID: "approve", ApprovedRoots: []skills.Root{{Scope: "user", Path: extra}}}
	for _, token := range []string{"", "invented-operator"} {
		f.call(t, token, "GET", "/v1/skills/check"+query, nil, 401)
		f.call(t, token, "POST", "/v1/skills/reload", change, 401)
	}
	f.call(t, client.Token, "POST", "/v1/skills/reload", change, 403)
	f.call(t, client.Token, "POST", "/v1/skills/reload", map[string]any{"workspace": workspace, "caller": "operator", "approved_roots": change.ApprovedRoots}, 403)
	f.call(t, client.Token, "GET", "/v1/skills/check?workspace="+url.QueryEscape(other), nil, 403)
	before := f.call(t, client.Token, "GET", "/v1/skills/check"+query, nil, 200)
	var report skills.CheckReport
	if err := json.Unmarshal(before, &report); err != nil || report.Revision != 0 || len(report.Roots) != 2 {
		t.Fatalf("denied mutation changed roots: %s %v", before, err)
	}
	skillFixture(t, extra, "external", "---\nname: external\ndescription: fixture\n---\nexternal body")
	receipt := f.call(t, f.operator, "POST", "/v1/skills/reload", change, 200)
	repeated := f.call(t, f.operator, "POST", "/v1/skills/reload", change, 200)
	if !reflect.DeepEqual(receipt, repeated) {
		t.Fatalf("unstable HTTP receipt: %s / %s", receipt, repeated)
	}
	after := f.call(t, client.Token, "GET", "/v1/skills/check"+query, nil, 200)
	if err := json.Unmarshal(after, &report); err != nil || report.Revision != 1 || len(report.Roots) != 3 ||
		len(report.Entries) != 1 || report.Entries[0].Descriptor.ID != "external" || !report.Entries[0].Descriptor.Available {
		t.Fatalf("approved root not exposed: %s %v", after, err)
	}
	f.call(t, client.Token, "GET", "/v1/skills/user/external"+query, nil, 200)
	f.call(t, f.operator, "GET", "/v1/skills/user/external?workspace="+url.QueryEscape(other), nil, 404)
	change.ApprovedRoots = []skills.Root{}
	f.call(t, f.operator, "POST", "/v1/skills/reload", change, 409)
	change.RequestID = "stale"
	f.call(t, f.operator, "POST", "/v1/skills/reload", change, 409)
	f.call(t, f.operator, "POST", "/v1/skills/reload", map[string]any{"workspace": workspace, "request_id": "missing-roots", "expected_revision": 1}, 400)
	f.call(t, f.operator, "POST", "/v1/skills/reload", map[string]any{"workspace": workspace, "request_id": "missing-revision", "approved_roots": []skills.Root{}}, 400)
	for _, selected := range []string{"{", "null", `[{"scope":"user","id":"external","sha256":"bad"}]`} {
		f.call(t, client.Token, "GET", "/v1/skills/check"+query+"&selected="+url.QueryEscape(selected), nil, 400)
	}
}

func TestSkillCatalogHTTPRejectsEscapesAndReportsAmbiguousIDs(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	workspace, user, extra, outside := canonicalTestWorkspace(t), canonicalTestWorkspace(t), canonicalTestWorkspace(t), canonicalTestWorkspace(t)
	f.engine.Skills.UserRoot = user
	if err := os.Symlink(outside, filepath.Join(workspace, "escape")); err != nil {
		t.Fatal(err)
	}
	query := "?workspace=" + url.QueryEscape(workspace)
	for _, root := range []skills.Root{
		{Scope: "workspace", Path: outside},
		{Scope: "workspace", Path: filepath.Join(workspace, "escape")},
		{Scope: "user", Path: "relative"},
		{Scope: "user", Path: user},
	} {
		f.call(t, f.operator, "POST", "/v1/skills/reload",
			skills.ReloadRequest{Workspace: workspace, RequestID: "escape", ApprovedRoots: []skills.Root{root}}, 400)
	}
	skillFixture(t, user, "same", "default source")
	skillFixture(t, extra, "same", "explicit source")
	f.call(t, f.operator, "POST", "/v1/skills/reload", skills.ReloadRequest{
		Workspace: workspace, RequestID: "duplicate-id", ApprovedRoots: []skills.Root{{Scope: "user", Path: extra}}}, 200)
	data := f.call(t, f.operator, "GET", "/v1/skills/check"+query, nil, 200)
	var report skills.CheckReport
	if err := json.Unmarshal(data, &report); err != nil || len(report.Entries) != 1 || report.Entries[0].Descriptor.Available ||
		report.Entries[0].Descriptor.SHA256 != "" || len(report.Entries[0].Sources) != 2 || report.Entries[0].Findings[0].Code != "ambiguous_id" {
		t.Fatalf("ambiguous ID diagnostic: %s %v", data, err)
	}
	data = f.call(t, f.operator, "GET", "/v1/skills"+query, nil, 200)
	var entries []skills.Descriptor
	if err := json.Unmarshal(data, &entries); err != nil || len(entries) != 1 || entries[0].Available {
		t.Fatalf("duplicate scope/ID leaked into list: %s %v", data, err)
	}
	f.call(t, f.operator, "GET", "/v1/skills/user/same"+query, nil, http.StatusConflict)
}

func TestSkillCatalogHTTPFailsClosedWhenRuntimeConfigurationDisappears(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	directory, workspace := t.TempDir(), canonicalTestWorkspace(t)
	db := storagecheck.ProfileDB(t, directory)
	catalog, err := skills.OpenSQL(t.Context(), db, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.engine.Skills = catalog
	storagecheck.OK(t, db.Write(t.Context(), func(tx *sql.Tx) error { _, err := tx.Exec(`DELETE FROM skills_catalog WHERE name='state'`); return err }))
	query := "?workspace=" + url.QueryEscape(workspace)
	for _, route := range []string{"/v1/skills", "/v1/skills/check", "/v1/skills/user/missing"} {
		f.call(t, f.operator, "GET", route+query, nil, 503)
	}
	f.call(t, f.operator, "POST", "/v1/skills/reload",
		skills.ReloadRequest{Workspace: workspace, RequestID: "repair", ApprovedRoots: []skills.Root{}}, 503)
	storagecheck.OK(t, db.Read(t.Context(), func(tx *sql.Tx) error {
		var n int
		err := tx.QueryRow(`SELECT count(*) FROM skills_catalog WHERE name='state'`).Scan(&n)
		if n != 0 {
			t.Fatal("HTTP repaired missing state")
		}
		return err
	}))
}
