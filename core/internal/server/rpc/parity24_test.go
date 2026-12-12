package rpc

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestParity24(t *testing.T) {
	for _, row := range []struct {
		id    string
		check func(*testing.T)
	}{
		{"1a", parityFiles}, {"1b", parityChecklist}, {"1c", parityEntry}, {"1d", parityImage},
		{"2a", parityRecall}, {"2b", parityPersonal}, {"3", paritySkills},
		{"4a", parityChild}, {"4b", parityCode}, {"5a", parityPages}, {"5b", parityOpen}, {"6", parityHelper},
		{"7", parityResearch}, {"8a", parityQuestions}, {"8b", parityInterview}, {"9", parityRepair}, {"10", parityApproval},
		{"11a", parityContinue}, {"11b", parityStop}, {"13a", parityUndo}, {"13b", parityRoute}, {"13c", parityUsage}, {"14", parityGuest},
	} {
		t.Run(row.id, row.check)
	}
}

func (s *parityService) both(t *testing.T, check func(*testing.T, paritySide)) {
	t.Helper()
	for _, mode := range []p.Attendance{p.Attended, p.Unattended} {
		t.Run(string(mode), func(t *testing.T) { check(t, s.side(t, mode)) })
	}
}

func parityFiles(t *testing.T) {
	const data = "parity-sentinel"
	s := parityServer(t, core.Config{}, parityCalls(parityBrief(),
		parityCall("write_file", `{"path":"marker","content":"parity-sentinel"}`),
		parityCall("read_file", `{"path":"marker"}`),
		parityCall("run_command", `{"argv":["/bin/cat","marker"]}`)))
	s.both(t, func(t *testing.T, v paritySide) {
		id := v.start(t, "file", "record")
		c := v.cut(t, id)
		verifyOriginal(t, filepath.Join(v.ws, "marker"), data)
		got := c.tool(t, "read_file")
		if got.IsError || !strings.Contains(got.Content, data) || !c.Request.AllowWrite || !c.Request.AllowExec {
			t.Fatal("missing read-back or grant")
		}
		msg := c.tool(t, "run_command")
		var command struct {
			Exit *int   `json:"exit_code"`
			Out  string `json:"output"`
		}
		if msg.IsError || json.Unmarshal([]byte(msg.Content), &command) != nil || command.Exit == nil || *command.Exit != 0 || command.Out != data {
			t.Fatalf("command receipt: %s", msg.Content)
		}
		if v.mode == p.Unattended && !slices.Equal(v.receipt(t, id).Changes, []string{"marker"}) {
			t.Fatal("missing changed path")
		}
	})
}

func parityChecklist(t *testing.T) {
	s := parityServer(t, core.Config{}, parityCalls(parityBrief(), parityCall("set_todo",
		`{"items":[{"id":"a","title":"first","status":"done"},{"id":"b","title":"second","status":"pending"}]}`)))
	s.both(t, func(t *testing.T, v paritySide) {
		c := v.cut(t, v.start(t, "list", "record"))
		var brief, checklist bool
		for _, e := range c.events {
			if b := e.Brief; b != nil {
				brief = slices.Equal(b.DoneWhen, []string{"stored"})
			}
			if list := e.Todo; len(list) != 0 {
				checklist = len(list) == 2 && list[0].ID == "a" && list[0].Status == "done" && list[1].ID == "b" && list[1].Status == "pending"
			}
		}
		if !brief || !checklist {
			t.Fatalf("brief=%t checklist=%t", brief, checklist)
		}
	})
}

func parityEntry(t *testing.T) {
	const instruction = "fixture-entry-735"
	s := parityServer(t, core.Config{}, parityCalls())
	s.both(t, func(t *testing.T, v paritySide) {
		if err := os.WriteFile(filepath.Join(v.ws, "AGENTS.md"), []byte(instruction), 0600); err != nil {
			t.Fatal(err)
		}
		for index, text := range []string{"first-input-marker", "second-input-marker"} {
			id := v.start(t, text, text)
			c := v.cut(t, id)
			count := 0
			for _, e := range c.events {
				if x := e.WorkspaceEntry; x != nil {
					if x.Workspace != v.ws || x.Instructions != "AGENTS.md" {
						t.Fatal(x)
					}
					count++
				}
			}
			if len(c.inputs) == 0 {
				t.Fatal("turn never reached the provider")
			}
			if count != 1 || (v.mode == p.Attended && c.SessionIndex != index+1) ||
				strings.Count(c.inputs[0].System, core.WorkspaceEntryHeader) != 1-index ||
				!strings.Contains(c.inputs[0].System, instruction) || !slices.ContainsFunc(c.inputs[0].Messages, func(m provider.Message) bool {
				return m.Role == provider.User && m.Content == "first-input-marker"
			}) {
				t.Fatalf("index=%d journal entries=%d model entry blocks=%d", c.SessionIndex, count, strings.Count(c.inputs[0].System, core.WorkspaceEntryHeader))
			}
			if index == 0 {
				v = v.followup(t, id)
			}
		}
	})
}

func parityImage(t *testing.T) {
	var img bytes.Buffer
	if err := png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	turn := provider.Turn{Hosted: []provider.HostedCall{{Call: provider.ToolCall{ID: "picture", Name: "image_generation", Hosted: true, Arguments: json.RawMessage(`{}`)}, Image: img.Bytes()}}}
	s := parityServer(t, core.Config{}, parityCalls(parityBrief(), turn))
	s.both(t, func(t *testing.T, v paritySide) {
		id := v.start(t, "image", "illustrate")
		c := v.cut(t, id)
		msg := c.tool(t, "picture")
		var saved struct {
			Path, ID, Outcome string
			FileSaved         bool `json:"file_saved"`
		}
		if len(c.inputs) < 2 || c.inputs[0].ImageGeneration || !c.inputs[1].ImageGeneration ||
			msg.IsError || json.Unmarshal([]byte(msg.Content), &saved) != nil || !saved.FileSaved || saved.Outcome != "applied" ||
			!filepath.IsLocal(saved.Path) || saved.ID != fmt.Sprintf("%x", sha256.Sum256(img.Bytes())) {
			t.Fatal("missing verified hosted output", msg.Content)
		}
		verifyOriginal(t, filepath.Join(v.ws, saved.Path), img.String())
	})
}
