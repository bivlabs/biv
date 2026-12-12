package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
)

const catalogHash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

const catalogReport = `{
 "observed_at":"2026-11-10T00:00:00Z","workspace":"/work","revision":0,
 "roots":[{"scope":"workspace","path":"/work/.agents/skills","default":true,"accessible":true}],
 "entries":[{"descriptor":{"scope":"workspace","id":"sample","name":"Sample","description":"","path":"/work/.agents/skills/sample/SKILL.md","sha256":"` + catalogHash + `","bytes":42,"available":true,"future":{"number":9007199254740993}},
 "sources":["/work/.agents/skills/sample/SKILL.md"],"findings":[{"code":"future_advisory","field":"","message":"advice"}],"declared_tools":[],"compatibility":""}],
 "excluded":[],"excluded_truncated":false,
 "selection_checks":[{"scope":"workspace","id":"sample","expected_sha256":"` + catalogHash + `","observed_sha256":"` + catalogHash + `","status":"match"}],
 "future":{"native":9007199254740993}
}`

func catalogObject(t *testing.T) map[string]any {
	t.Helper()
	var object map[string]any
	if err := json.Unmarshal([]byte(catalogReport), &object); err != nil {
		t.Fatal(err)
	}
	return object
}

func TestSkillCatalogNativeReportAndRequestBinding(t *testing.T) {
	var report SkillCheckReport
	if err := json.Unmarshal([]byte(catalogReport), &report); err != nil {
		t.Fatal(err)
	}
	selected := []SkillRef{{Scope: "workspace", ID: "sample", SHA256: catalogHash}}
	if err := report.ValidateFor("/work", "workspace", selected); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(report)
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(catalogReport)); err != nil {
		t.Fatal(err)
	}
	if err != nil || !bytes.Equal(encoded, compact.Bytes()) {
		t.Fatalf("native report changed: %s %v", encoded, err)
	}
	for _, tc := range []struct {
		workspace, scope string
		selected         []SkillRef
	}{
		{"/foreign", "workspace", selected},
		{"/work", "user", selected},
		{"/work", "workspace", nil},
		{"/work", "workspace", []SkillRef{{Scope: "user", ID: "sample", SHA256: catalogHash}}},
		{"/work", "workspace", []SkillRef{{Scope: "workspace", ID: "sample", SHA256: strings.Repeat("b", 64)}}},
	} {
		if err := report.ValidateFor(tc.workspace, tc.scope, tc.selected); !errors.Is(err, ErrProtocol) {
			t.Fatalf("foreign request accepted: %+v %v", tc, err)
		}
	}
}

func TestSkillCheckReportListsThePackButNoReloadApprovesIt(t *testing.T) {
	pack := strings.Replace(catalogReport, `"roots":[`, `"roots":[{"scope":"pack","path":"/biv/skills","default":true,"accessible":true},`, 1)
	pack = strings.Replace(pack, `"entries":[`, `"entries":[{"descriptor":{"scope":"pack","id":"code-craft","name":"code-craft","description":"d","path":"/biv/skills/code-craft/SKILL.md","sha256":"`+catalogHash+`","bytes":3,"available":true},"sources":["/biv/skills/code-craft/SKILL.md"],"findings":[],"declared_tools":[],"compatibility":""},`, 1)
	var report SkillCheckReport
	selected := []SkillRef{{Scope: "workspace", ID: "sample", SHA256: catalogHash}}
	if err := json.Unmarshal([]byte(pack), &report); err != nil || report.ValidateFor("/work", "all", selected) != nil {
		t.Fatalf("a report with the pack's root and a pack skill was refused: %v %v", err, report.ValidateFor("/work", "all", selected))
	}
	other := strings.Replace(pack, `"scope":"pack","path":"/biv/skills"`, `"scope":"project","path":"/biv/skills"`, 1)
	if err := json.Unmarshal([]byte(other), &report); err == nil && report.Validate() == nil {
		t.Fatal("a root of an unknown scope was taken")
	}
	relative := strings.Replace(pack, `"path":"/biv/skills"`, `"path":"biv/skills"`, 1)
	if err := json.Unmarshal([]byte(relative), &report); err == nil && report.Validate() == nil {
		t.Fatal("a pack root with a relative path was taken")
	}
	if ValidateSkillCheck("/work", "pack", nil) != nil || ValidateSkillCheck("/work", "project", nil) == nil {
		t.Fatal("a check of the pack was refused, or one of an unknown scope was taken")
	}
	reload := SkillReloadRequest{Workspace: "/work", RequestID: "change_1", ApprovedRoots: []SkillRoot{{Scope: "pack", Path: "/biv/skills"}}}
	if err := reload.Validate(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a reload approved the pack's root: %v", err)
	}
}

func TestSkillCatalogRejectsIncompleteAndMalformedReports(t *testing.T) {
	cases := map[string]func(map[string]any){
		"revision missing":    func(v map[string]any) { delete(v, "revision") },
		"truncation missing":  func(v map[string]any) { delete(v, "excluded_truncated") },
		"null roots":          func(v map[string]any) { v["roots"] = nil },
		"null entries":        func(v map[string]any) { v["entries"] = nil },
		"null excluded":       func(v map[string]any) { v["excluded"] = nil },
		"null selections":     func(v map[string]any) { v["selection_checks"] = nil },
		"invalid time":        func(v map[string]any) { v["observed_at"] = "" },
		"negative revision":   func(v map[string]any) { v["revision"] = -1 },
		"relative workspace":  func(v map[string]any) { v["workspace"] = "work" },
		"duplicate roots":     func(v map[string]any) { a := v["roots"].([]any); v["roots"] = append(a, a[0]) },
		"duplicate entries":   func(v map[string]any) { a := v["entries"].([]any); v["entries"] = append(a, a[0]) },
		"duplicate selection": func(v map[string]any) { a := v["selection_checks"].([]any); v["selection_checks"] = append(a, a[0]) },
		"many roots":          func(v map[string]any) { v["roots"] = make([]SkillRootStatus, 11) },
		"many entries": func(v map[string]any) {
			entries := make([]any, 10001)
			for i := range entries {
				entries[i] = v["entries"].([]any)[0]
			}
			v["entries"] = entries
		},
		"many excluded": func(v map[string]any) { v["excluded"] = make([]SkillExcludedEntry, 257) },
		"many selected": func(v map[string]any) { v["selection_checks"] = make([]SkillSelectionCheck, 9) },
	}
	for _, field := range []string{"default", "accessible", "scope", "path"} {
		cases["root missing "+field] = func(v map[string]any) { delete(v["roots"].([]any)[0].(map[string]any), field) }
	}
	for _, field := range []string{"descriptor", "sources", "findings", "declared_tools", "compatibility"} {
		cases["entry missing "+field] = func(v map[string]any) { delete(v["entries"].([]any)[0].(map[string]any), field) }
	}
	for _, field := range []string{"description", "bytes", "available"} {
		cases["descriptor missing "+field] = func(v map[string]any) {
			delete(v["entries"].([]any)[0].(map[string]any)["descriptor"].(map[string]any), field)
		}
	}
	for _, field := range []string{"code", "field", "message"} {
		cases["finding missing "+field] = func(v map[string]any) {
			delete(v["entries"].([]any)[0].(map[string]any)["findings"].([]any)[0].(map[string]any), field)
		}
	}
	for _, status := range []string{"future", "changed", "missing", "unavailable"} {
		cases["invalid selection "+status] = func(v map[string]any) {
			v["selection_checks"].([]any)[0].(map[string]any)["status"] = status
		}
	}
	for _, field := range []string{"expected_sha256", "observed_sha256"} {
		cases["invalid "+field] = func(v map[string]any) {
			v["selection_checks"].([]any)[0].(map[string]any)[field] = strings.Repeat("x", 64)
		}
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			object := catalogObject(t)
			mutate(object)
			data, err := json.Marshal(object)
			if err != nil {
				t.Fatal(err)
			}
			var report SkillCheckReport
			if err := json.Unmarshal(data, &report); !errors.Is(err, ErrProtocol) {
				t.Fatalf("malformed report accepted: %s %v", data, err)
			}
		})
	}
}

func TestSkillCatalogAmbiguousEntryRemainsOneUnavailableDescriptor(t *testing.T) {
	object := catalogObject(t)
	entry := object["entries"].([]any)[0].(map[string]any)
	d := entry["descriptor"].(map[string]any)
	d["available"], d["problem"] = false, "ambiguous ID"
	delete(d, "sha256")
	entry["sources"] = append(entry["sources"].([]any), "/work/additional/sample/SKILL.md")
	check := object["selection_checks"].([]any)[0].(map[string]any)
	check["status"], check["problem"] = "unavailable", "ambiguous ID"
	delete(check, "observed_sha256")
	data, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	var report SkillCheckReport
	if err := json.Unmarshal(data, &report); err != nil || len(report.Entries) != 1 || len(report.Entries[0].Sources) != 2 {
		t.Fatalf("ambiguous descriptor lost: %+v %v", report, err)
	}
}

func TestSkillCatalogKeepsObservedHashWhenCompetingRootIsUnreadable(t *testing.T) {
	object := catalogObject(t)
	object["roots"] = append(object["roots"].([]any), map[string]any{
		"scope": "workspace", "path": "/work/additional", "default": false,
		"accessible": false, "problem": "permission denied",
	})
	check := object["selection_checks"].([]any)[0].(map[string]any)
	check["status"], check["problem"] = "unavailable", "another root could contain this ID"
	data, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	var report SkillCheckReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatalf("a known hash was discarded because another root was unreadable: %v", err)
	}
	selected := []SkillRef{{Scope: "workspace", ID: "sample", SHA256: catalogHash}}
	if err := report.ValidateFor("/work", "all", selected); err != nil ||
		report.SelectionChecks[0].Status != "unavailable" || report.SelectionChecks[0].ObservedSHA256 != catalogHash {
		t.Fatalf("observation or uncertainty was lost: %+v %v", report.SelectionChecks, err)
	}
}

func TestSkillReloadRequestValidationAndExplicitEmptyRoots(t *testing.T) {
	valid := SkillReloadRequest{Workspace: "/core/work", RequestID: "change_1", ApprovedRoots: []SkillRoot{}}
	data, err := json.Marshal(valid)
	if err != nil || !strings.Contains(string(data), `"expected_revision":0`) || !strings.Contains(string(data), `"approved_roots":[]`) {
		t.Fatalf("explicit empty mutation lost: %s %v", data, err)
	}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	valid.ApprovedRoots = []SkillRoot{{Scope: "user", Path: "/core/does-not-exist-here"}}
	if err := valid.Validate(); err != nil {
		t.Fatalf("client inspected core-machine disk: %v", err)
	}
	for name, mutate := range map[string]func(*SkillReloadRequest){
		"nil roots":     func(v *SkillReloadRequest) { v.ApprovedRoots = nil },
		"many roots":    func(v *SkillReloadRequest) { v.ApprovedRoots = make([]SkillRoot, 9) },
		"empty ID":      func(v *SkillReloadRequest) { v.RequestID = "" },
		"long ID":       func(v *SkillReloadRequest) { v.RequestID = strings.Repeat("a", 81) },
		"bad ID":        func(v *SkillReloadRequest) { v.RequestID = "a/b" },
		"max revision":  func(v *SkillReloadRequest) { v.ExpectedRevision = math.MaxUint64 },
		"relative":      func(v *SkillReloadRequest) { v.ApprovedRoots = []SkillRoot{{Scope: "user", Path: "relative"}} },
		"unclean":       func(v *SkillReloadRequest) { v.ApprovedRoots = []SkillRoot{{Scope: "user", Path: "/a/../b"}} },
		"foreign scope": func(v *SkillReloadRequest) { v.ApprovedRoots = []SkillRoot{{Scope: "other", Path: "/a"}} },
		"foreign workspace": func(v *SkillReloadRequest) {
			v.ApprovedRoots = []SkillRoot{{Scope: "workspace", Path: "/core/work-other"}}
		},
		"default": func(v *SkillReloadRequest) {
			v.ApprovedRoots = []SkillRoot{{Scope: "workspace", Path: "/core/work/.agents/skills"}}
		},
		"duplicate": func(v *SkillReloadRequest) { v.ApprovedRoots = append(v.ApprovedRoots, v.ApprovedRoots[0]) },
	} {
		t.Run(name, func(t *testing.T) {
			input := valid
			mutate(&input)
			if !errors.Is(input.Validate(), ErrInvalid) {
				t.Fatal("invalid mutation accepted")
			}
		})
	}
}

func TestSkillReloadReceiptNativeAndComplete(t *testing.T) {
	body := `{"workspace":"/work","request_id":"change","revision":1,"updated_at":"2026-11-10T00:00:00Z","future":9007199254740993}`
	var receipt SkillReloadReceipt
	if err := json.Unmarshal([]byte(body), &receipt); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(receipt)
	if err != nil || string(data) != body {
		t.Fatalf("receipt changed: %s %v", data, err)
	}
	for _, field := range []string{"workspace", "request_id", "revision", "updated_at"} {
		var object map[string]json.RawMessage
		if err := json.Unmarshal([]byte(body), &object); err != nil {
			t.Fatal(err)
		}
		delete(object, field)
		data, err := json.Marshal(object)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, &receipt); !errors.Is(err, ErrProtocol) {
			t.Fatalf("missing %s accepted: %v", field, err)
		}
	}
}
