package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/skills"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

const (
	packBody = "---\nname: A\ndescription: Reference lookup\n---\n"
	offBody  = "disabled-document-c5973e65"
	refBytes = "reference-2752b058\n"
)

type packSkillBackend struct {
	provider.Backend
	choice string
}

func (b packSkillBackend) Get(_ context.Context, _ provider.Name, mode provider.AuthMode) (provider.Credential, error) {
	return provider.Credential{Mode: mode, AccessToken: "fixture"}, nil
}

func (b packSkillBackend) Complete(_ context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
	if strings.Contains(in.System, offBody) || slices.ContainsFunc(in.Messages, func(m provider.Message) bool {
		return strings.Contains(m.Content, offBody)
	}) {
		return provider.Turn{}, fmt.Errorf("disabled document in model input")
	}
	last := in.Messages[len(in.Messages)-1]
	if last.Role == provider.User {
		if !slices.ContainsFunc(in.Tools, func(d provider.Tool) bool { return d.Name == "skill_select" }) {
			return provider.Turn{}, fmt.Errorf("missing skill_select offer")
		}
		if b.choice != "" {
			args := fmt.Sprintf(`{"skills":[{"scope":"pack","id":%q}],"reason":"fixture"}`, b.choice)
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "select", Name: "skill_select", Arguments: json.RawMessage(args)}}}, nil
		}
	}
	if last.ToolCallID == "select" && !last.IsError {
		return provider.Turn{ToolCalls: []provider.ToolCall{
			{ID: "read", Name: "skill_read", Arguments: json.RawMessage(`{"scope":"pack","id":"A","path":"ref.txt"}`)},
			{ID: "off", Name: "skill_read", Arguments: json.RawMessage(`{"scope":"pack","id":"off","path":"SKILL.md"}`)},
		}}, nil
	}
	return provider.Turn{Text: "done"}, nil
}

func packSkillFile(t *testing.T, root, id, body string) {
	t.Helper()
	dir := filepath.Join(root, id)
	storagecheck.OK(t, os.MkdirAll(dir, 0700))
	path := filepath.Join(dir, "SKILL.md")
	storagecheck.OK(t, os.WriteFile(path, []byte(body), 0600))
}

func packRunEvents(t *testing.T, ctx context.Context, engine *core.Engine, id core.RunID) []core.Event {
	t.Helper()
	for {
		run, events, changed, err := engine.Snapshot(id, 0)
		storagecheck.OK(t, err)
		switch run.State {
		case core.Completed:
			return events
		case core.Running:
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-changed:
			}
		default:
			t.Fatalf("run state %s: %s", run.State, run.Error)
		}
	}
}

func TestPackCandidatesBoundAfterRestrictions(t *testing.T) {
	ctx := t.Context()
	user := t.TempDir()
	catalog, err := skills.OpenSQL(ctx, storagecheck.ProfileDB(t, t.TempDir()), user)
	storagecheck.OK(t, err)
	ws, err := filepath.EvalSymlinks(t.TempDir())
	storagecheck.OK(t, err)
	packSkillFile(t, user, "user-only", packBody)
	packSkillFile(t, filepath.Join(ws, ".agents", "skills"), "folder-only", packBody)
	_, err = catalog.DecideFolderSkills(ctx, ws, skills.FolderAllowed)
	storagecheck.OK(t, err)
	off := []string{"pack/p00"}
	if p := packCandidates(ctx, catalog, ws, off); p != nil {
		t.Fatalf("empty pack with other scopes available: %+v", p)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	storagecheck.OK(t, err)
	_, err = catalog.AddPackRoot(ctx, root)
	storagecheck.OK(t, err)
	for i := range 66 {
		packSkillFile(t, root, fmt.Sprintf("p%02d", i), packBody)
	}
	p := packCandidates(ctx, catalog, ws, off)
	if p == nil || len(p.Candidates) != 64 || p.MaxCalls != 3 || p.MaxBytes != 512<<10 || p.Tasks {
		t.Fatalf("bounded pack policy: %+v", p)
	}
	for i, ref := range p.Candidates {
		if ref.Scope != "pack" || ref.ID != fmt.Sprintf("p%02d", i+1) {
			t.Fatalf("candidate %d: %+v", i, ref)
		}
	}
}

func TestPackSkillOfferedSelectedAndSettled(t *testing.T) {
	for _, tc := range []struct{ outcome, choice string }{
		{"not-used", ""}, {"selected", "A"}, {"failed", "gone"},
	} {
		t.Run(tc.outcome, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			b := packSkillBackend{choice: tc.choice}
			engine, err := activefixture.New(t, ctx, core.Config{Directory: t.TempDir(), Credentials: b,
				Backends: map[provider.Name]provider.Backend{provider.OpenAI: b}})
			storagecheck.OK(t, err)
			t.Cleanup(func() { storagecheck.OK(t, engine.Close()) })
			root, err := filepath.EvalSymlinks(t.TempDir())
			storagecheck.OK(t, err)
			ws, err := filepath.EvalSymlinks(t.TempDir())
			storagecheck.OK(t, err)
			packSkillFile(t, root, "A", packBody)
			packSkillFile(t, root, "off", packBody+offBody)
			storagecheck.OK(t, os.Mkdir(filepath.Join(root, "missing"), 0700))
			storagecheck.OK(t, os.WriteFile(filepath.Join(root, "A", "ref.txt"), []byte(refBytes), 0600))
			_, err = engine.Skills.AddPackRoot(ctx, root)
			storagecheck.OK(t, err)
			off := []string{"pack/off", "workspace/A", "pack/unknown"}
			if tc.choice == "gone" {
				packSkillFile(t, root, "gone", packBody)
				packSkillFile(t, root, "changed", packBody)
			}
			req := core.Request{RequestID: "skills", Workspace: ws, Mode: "work", Prompt: "lookup",
				Provider: provider.OpenAI, Auth: provider.APIKey, Model: "fixture", MaxTurns: 4,
				Loop: core.LoopRequest{Version: 1}, AutoSkills: packCandidates(ctx, engine.Skills, ws, off)}
			if tc.choice == "gone" {
				storagecheck.OK(t, os.Remove(filepath.Join(root, "gone", "SKILL.md")))
				packSkillFile(t, root, "changed", packBody+"x")
			}
			run, err := engine.Submit(ctx, req)
			storagecheck.OK(t, err)
			events := packRunEvents(t, ctx, engine, run.ID)
			terminal := events[len(events)-1]
			if terminal.Kind != "state" || terminal.Run == nil || terminal.Run.State != core.Completed {
				t.Fatalf("last event: %v", terminal)
			}
			var receipts []core.SkillSelection
			results := map[string]provider.Message{}
			for _, ev := range events[:len(events)-1] {
				if ev.Kind == "skill_selection" {
					receipts = append(receipts, *ev.SkillSelection)
				}
				if ev.Kind == "message" && ev.Message.Role == provider.ToolRole {
					results[ev.Message.ToolCallID] = *ev.Message
				}
			}
			if len(receipts) != 2 || receipts[0].Outcome != "prepared" || receipts[1].Outcome != tc.outcome {
				t.Fatalf("selection receipts: %+v", receipts)
			}
			wantSHA := fmt.Sprintf("%x", sha256.Sum256([]byte(packBody)))
			offer := receipts[0].Candidates
			if len(offer) != 1 || offer[0].Scope != "pack" || offer[0].ID != "A" || offer[0].SHA256 != wantSHA {
				t.Fatalf("offer: %+v", offer)
			}
			settled := receipts[1]
			switch tc.outcome {
			case "not-used":
				if settled.Calls != 0 || len(settled.Selected) != 0 || len(results) != 0 {
					t.Fatalf("unused: %+v, results %v", settled, results)
				}
			case "selected":
				doc := settled.Selected
				if len(doc) != 1 || doc[0].ID != "A" || doc[0].Scope != "pack" || doc[0].SHA256 != wantSHA || doc[0].Content != packBody {
					t.Fatalf("loaded: %+v", doc)
				}
				if len(results) != 3 || results["select"].ToolCallID != "select" || results["select"].IsError || !results["off"].IsError || results["read"].IsError {
					t.Fatalf("tool results: %+v", results)
				}
				var ref skills.Reference
				storagecheck.OK(t, json.Unmarshal([]byte(results["read"].Content), &ref))
				if ref != (skills.Reference{Scope: "pack", ID: "A", Path: "ref.txt", Content: refBytes,
					SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(refBytes)))}) {
					t.Fatalf("read reference: %+v", ref)
				}
			case "failed":
				drops := receipts[0].Dropped
				if len(drops) != 2 || drops[0].ID != "changed" || drops[0].Status != "changed" || drops[0].ObservedSHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(packBody+"x"))) ||
					drops[1].ID != "gone" || drops[1].Status != "missing" {
					t.Fatalf("stale pins: %+v", drops)
				}
				if len(settled.Selected) != 0 || !slices.Equal(settled.Requested, []core.SkillChoice{{Scope: "pack", ID: "gone"}}) ||
					settled.ToolCallID != "select" || !results["select"].IsError {
					t.Fatalf("fallback: %+v, results %v", settled, results)
				}
			}
		})
	}
}
