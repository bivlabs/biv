package protocol

import (
	"errors"
	"runtime/debug"
	"strings"
	"testing"
)

func setupReceipt(setup string) string {
	return `{"version":1,"started":false,"runtime":{"product":"biv-core","version":1,"instance_id":"i1","pid":7,"socket":"/d/core.sock","data_dir":"/d","features":["runtime.prepare.v1","runtime.clients.v1"],"executable":"/bin/biv-core","executable_sha256":"` +
		strings.Repeat("ab", 32) + `"}` + setup + `}`
}

func TestASetupReceiptNamesItsExpiryAndBuildOrTheWorkItWaitsFor(t *testing.T) {
	for _, status := range []string{SetupCreated, SetupRenewed, SetupUnchanged} {
		receipt, err := ParseSetupReceipt([]byte(setupReceipt(`,"setup":{"status":"`+status+`","expires_at":"2026-12-21T09:00:00Z"}`)), "/d")
		if err != nil || receipt.Setup.Status != status || receipt.Setup.ExpiresAt == nil || receipt.Runtime.Executable != "/bin/biv-core" {
			t.Fatalf("%s: %+v %v", status, receipt.Setup, err)
		}
	}
	waiting, err := ParseSetupReceipt([]byte(setupReceipt(`,"setup":{"status":"waiting","active_work":3}`)), "/d")
	if err != nil || waiting.Setup.ActiveWork != 3 {
		t.Fatalf("waiting: %+v %v", waiting.Setup, err)
	}
	for name, bad := range map[string]string{
		"no setup":       setupReceipt(""),
		"unknown status": setupReceipt(`,"setup":{"status":"pending","expires_at":"2026-12-21T09:00:00Z"}`),
		"no expiry":      setupReceipt(`,"setup":{"status":"created"}`),
		"idle waiting":   setupReceipt(`,"setup":{"status":"waiting"}`),
		"short digest":   strings.Replace(setupReceipt(`,"setup":{"status":"created","expires_at":"2026-12-21T09:00:00Z"}`), strings.Repeat("ab", 32), "ab", 1),
		"relative build": strings.Replace(setupReceipt(`,"setup":{"status":"created","expires_at":"2026-12-21T09:00:00Z"}`), "/bin/biv-core", "biv-core", 1),
		"unclean build":  strings.Replace(setupReceipt(`,"setup":{"status":"created","expires_at":"2026-12-21T09:00:00Z"}`), "/bin/biv-core", "/bin/../bin/biv-core", 1),
		"other instance": strings.Replace(setupReceipt(`,"setup":{"status":"created","expires_at":"2026-12-21T09:00:00Z"}`), `"data_dir":"/d"`, `"data_dir":"/e"`, 1),
	} {
		if _, err := ParseSetupReceipt([]byte(bad), "/d"); !errors.Is(err, ErrProtocol) {
			t.Errorf("%s was taken: %v", name, err)
		}
	}
}

func TestFolderSkillsCheckTheirFolderAndNameTheSkills(t *testing.T) {
	status := FolderSkills{Workspace: "/w", Decision: FolderSkillsUndecided, Count: 3,
		Skills: []FolderSkillID{{ID: "review", Name: "review"}, {ID: "deploy"}, {ID: "lint", Name: "Lint"}}}
	if err := status.Validate("/w"); err != nil {
		t.Fatal(err)
	}
	if got := status.Names(2); got != "review, deploy, 1 more" {
		t.Fatalf("names: %q", got)
	}
	if got := status.Names(8); got != "review, deploy, Lint" {
		t.Fatalf("all names: %q", got)
	}
	for _, decision := range []string{FolderSkillsAllowed, FolderSkillsDeclined, FolderSkillsUserRoot} {
		status.Decision = decision
		if err := status.Validate("/w"); err != nil {
			t.Errorf("%s: %v", decision, err)
		}
	}
	for name, bad := range map[string]FolderSkills{
		"unknown decision":  {Workspace: "/w", Decision: "maybe"},
		"another folder":    {Workspace: "/v", Decision: FolderSkillsAllowed},
		"negative count":    {Workspace: "/w", Decision: FolderSkillsAllowed, Count: -1},
		"more than counted": {Workspace: "/w", Decision: FolderSkillsAllowed, Count: 0, Skills: []FolderSkillID{{ID: "a"}}},
	} {
		if err := bad.Validate("/w"); !errors.Is(err, ErrProtocol) {
			t.Errorf("%s was taken: %v", name, err)
		}
	}
}

func TestAShortBuildVersionIsTheModuleVersionElseTheRevision(t *testing.T) {
	for _, tc := range []struct {
		info debug.BuildInfo
		want string
	}{
		{debug.BuildInfo{Main: debug.Module{Version: "v0.2.0"}}, "v0.2.0"},
		{debug.BuildInfo{Main: debug.Module{Version: "(devel)"}, Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: "0123456789abcdef0123"}}}, "0123456789ab"},
		{debug.BuildInfo{Main: debug.Module{Version: "(devel)"}, Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: "abc"}}}, "abc"},
		{debug.BuildInfo{}, "development"},
	} {
		if got := ShortBuildVersion(&tc.info); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.info.Main, got, tc.want)
		}
	}
}
