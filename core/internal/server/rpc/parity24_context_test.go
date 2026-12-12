package rpc

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func parityRecall(t *testing.T) {
	s := parityServer(t, core.Config{}, parityCalls())
	seed := func(ws, name string) memory.Entry {
		t.Helper()
		v, err := s.engine.Memory.Apply(t.Context(), memory.Change{Key: memory.Key{Workspace: ws, Scope: "workspace", ID: name},
			RequestID: name, Content: name}, memory.Origin{Kind: "operator"})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	foreign := seed(matrixDir(t), "foreign-note-marker")
	s.both(t, func(t *testing.T, v paritySide) {
		local := seed(v.ws, string(v.mode)+"-note-marker")
		for _, off := range []bool{false, true} {
			key := fmt.Sprint(off)
			c := v.cut(t, v.start(t, key, "read notes"))
			got := uint64(0)
			for _, ev := range c.events {
				if ev.Memory != nil {
					for _, entry := range ev.Memory.Entries {
						if entry.Key == local.Key {
							got = entry.Revision
						}
						if entry.Key == foreign.Key {
							t.Fatal("foreign projection")
						}
					}
				}
			}
			if len(c.inputs) == 0 || strings.Contains(c.inputs[0].System, foreign.Content) ||
				strings.Contains(c.inputs[0].System, local.Content) == off || (!off && got != local.Revision) || (off && got != 0) {
				t.Fatalf("off=%t revision=%d", off, got)
			}
			if !off {
				control := memory.ControlKey{Workspace: v.ws, SessionID: string(v.thread)}
				cur, err := s.engine.MemoryControl(t.Context(), control)
				if err != nil {
					t.Fatal(err)
				}
				_, err = s.engine.ChangeMemoryControl(t.Context(), memory.ControlChange{ControlKey: control, Mode: memory.MemoryOff,
					RequestID: string(v.mode), ExpectedRevision: cur.Revision}, core.MemoryControlAccess{User: true, Workspace: true})
				if err != nil {
					t.Fatal(err)
				}
			}
		}
	})
}

func parityPersonal(t *testing.T) {
	s := parityServer(t, core.Config{}, parityCalls())
	s.both(t, func(t *testing.T, v paritySide) {
		c := v.cut(t, v.start(t, "depth", "explain in detail"))
		marked := false
		for _, ev := range c.events {
			marked = marked || ev.Owner != nil
		}
		entry, err := s.engine.ReadMemory(t.Context(), memory.Key{Scope: "workspace", Workspace: v.ws, ID: "fact-explanation-depth"})
		if v.mode == p.Unattended {
			if marked || c.Request.OwnerInput != nil || c.Request.AllowMemoryWrite || !errors.Is(err, memory.ErrNotFound) {
				t.Fatal("pipe acquired a personal mark or effect", err)
			}
		} else if !marked || err != nil || entry.Content != "detailed" || entry.Metadata == nil || len(entry.Metadata.Sources) != 1 || entry.Metadata.Sources[0].RunID != string(c.ID) {
			t.Fatal("missing typed correction", err)
		}
	})
}

func paritySkills(t *testing.T) {
	s := parityServer(t, core.Config{}, &parityModel{reply: func(_ context.Context, in provider.Input, n int) (provider.Turn, error) {
		if n == 1 && in.Messages[len(in.Messages)-1].Content == "lookup" {
			return parityCall("skill_select", `{"skills":[{"scope":"pack","id":"lookup"}],"reason":"inspect"}`), nil
		}
		return provider.Turn{Text: "42"}, nil
	}})
	root := matrixDir(t)
	const body = "---\nname: lookup\ndescription: Read a fixture\n---\n"
	if err := os.Mkdir(filepath.Join(root, "lookup"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "lookup", "SKILL.md"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.engine.Skills.AddPackRoot(t.Context(), root); err != nil {
		t.Fatal(err)
	}
	s.both(t, func(t *testing.T, v paritySide) {
		c := v.cut(t, v.start(t, "skill", "calculate"))
		pin, unused := false, false
		for _, e := range c.events {
			if sel := e.SkillSelection; sel != nil {
				switch sel.Outcome {
				case "prepared":
					pin = len(sel.Candidates) == 1 && sel.Candidates[0].ID == "lookup" && sel.Candidates[0].SHA256 == fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
				case "not-used":
					unused = sel.Calls == 0 && len(sel.Selected) == 0
				}
			}
		}
		if !pin || !unused {
			t.Fatalf("pin=%t unused=%t", pin, unused)
		}
		c = v.cut(t, v.start(t, "choose-skill", "lookup"))
		for _, e := range c.events {
			if x := e.SkillSelection; x != nil && x.Outcome == "selected" && len(x.Selected) == 1 && x.Selected[0].Content == body && x.Selected[0].Scope == "pack" {
				return
			}
		}
		t.Fatal("missing selected pack bytes", c.tool(t, "skill_select").Content)
	})
}
