package present

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

const renameTool = "rename_symbol"

type renameReply struct {
	State    string   `json:"state"`
	Fallback string   `json:"fallback"`
	Files    []string `json:"files"`
}

func renameStarted(words *phrases, call provider.ToolCall, detail *protocol.ItemDetail) protocol.Display {
	var args struct {
		Name    string `json:"name"`
		NewName string `json:"new_name"`
	}
	_ = json.Unmarshal(call.Arguments, &args)
	detail.Edit = &protocol.EditDetail{Old: args.Name, New: args.NewName}
	return renameWords(words[renameRunning], detail.Edit, 0)
}

func renameResult(content string, detail *protocol.ItemDetail) *renameReply {
	var reply renameReply
	if json.Unmarshal([]byte(content), &reply) != nil || reply.State == "" {
		return nil
	}
	detail.Paths = reply.Files
	return &reply
}

func renameDone(words *phrases, r renameReply, detail *protocol.ItemDetail) protocol.Display {
	k := renameNothing
	switch {
	case r.State == "partial":
		k = renamePartial
	case r.State == "renamed" && len(r.Files) == 1:
		k = renameOne
	case r.State == "renamed" && len(r.Files) > 1:
		k = renameMany
	case r.State == "not_found" && r.Fallback == "rename_by_text":
		k = renameByText
	case r.State == "not_found":
		k = renameNotFound
	case r.State == "ambiguous":
		k = renameAmbiguous
	case r.State == "refused":
		k = renameRefused
	}
	return renameWords(words[k], detail.Edit, len(detail.Paths))
}

func renameWords(w protocol.Display, names *protocol.EditDetail, files int) protocol.Display {
	count := strconv.Itoa(files)
	fill := func(s string) string {
		slots := strings.Count(s, "#1") + strings.Count(s, "#2")
		if slots == 0 {
			return strings.ReplaceAll(s, "#3", count)
		}
		rest := routeCells(strings.NewReplacer("#1", "", "#2", "", "#3", count).Replace(s))
		limit := min(24, (60-rest)/slots)
		return strings.NewReplacer("#1", clipCells(names.Old, limit), "#2", clipCells(names.New, limit), "#3", count).Replace(s)
	}
	w.Doing, w.Done = fill(w.Doing), fill(w.Done)
	return w
}
