package cli_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestCLIRegistersSkillPackRootsThroughTheOperatorAPI(t *testing.T) {
	h := newHarness(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "pack edits must not reach a provider", http.StatusBadRequest)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	pack, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(pack, "git-ops"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pack, "git-ops", "SKILL.md"), []byte("---\nname: \"git-ops\"\ndescription: \"Pick for git\"\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}
	step := func(want []string, args ...string) {
		t.Helper()
		data, err := h.run(ctx, append([]string{"skills", "packs"}, args...)...)
		var printed struct {
			Packs []string `json:"packs"`
		}
		if err != nil || json.Unmarshal(data, &printed) != nil || !slices.Equal(printed.Packs, want) {
			t.Fatalf("%v: %s %v", args, data, err)
		}
	}
	step([]string{}, "list")
	step([]string{pack}, "add", pack)
	step([]string{pack}, "list")
	listed, err := h.engine.Skills.List(ctx, workspace, "pack")
	if err != nil || len(listed) != 1 || listed[0].ID != "git-ops" || !listed[0].Available {
		t.Fatalf("registered pack not listed: %+v %v", listed, err)
	}
	step([]string{}, "remove", pack)
	for _, args := range [][]string{{}, {"list", "extra"}, {"add"}, {"rename", pack}, {"add", filepath.Join(pack, "absent")}} {
		if _, err := h.run(ctx, append([]string{"skills", "packs"}, args...)...); err == nil {
			t.Fatalf("%v accepted", args)
		}
	}
}

func TestCLIShowsAllowsAndDeclinesAFoldersOwnSkills(t *testing.T) {
	h := newHarness(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "folder decisions must not reach a provider", http.StatusBadRequest)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	h.engine.Skills.UserRoot = t.TempDir()
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(workspace, ".agents", "skills", "review"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, ".agents", "skills", "review", "SKILL.md"), []byte("review"), 0600); err != nil {
		t.Fatal(err)
	}
	step := func(action, want string) {
		t.Helper()
		data, err := h.run(ctx, "skills", "folders", action, workspace)
		var printed struct {
			Folder   string `json:"folder"`
			Decision string `json:"decision"`
			Count    int    `json:"count"`
		}
		if err != nil || json.Unmarshal(data, &printed) != nil || printed.Decision != want || printed.Count != 1 || printed.Folder != workspace {
			t.Fatalf("%s: %s %v", action, data, err)
		}
		listed, err := h.engine.Skills.List(ctx, workspace, "workspace")
		if err != nil || len(listed) != map[string]int{"allowed": 1}[want] {
			t.Fatalf("%s: catalog %+v %v", action, listed, err)
		}
	}
	step("show", "undecided")
	step("allow", "allowed")
	step("decline", "declined")
	for _, args := range [][]string{{"forget", workspace}, {"allow"}, {"allow", filepath.Join(workspace, "absent")}} {
		if _, err := h.run(ctx, append([]string{"skills", "folders"}, args...)...); err == nil {
			t.Fatalf("%v accepted", args)
		}
	}
}
