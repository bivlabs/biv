package protocol

import (
	"encoding/json"
	"fmt"
	"time"
)

type WorkspaceInspection struct {
	Workspace           string            `json:"workspace"`
	Kind                string            `json:"kind"`
	Entries             int               `json:"entries"`
	Files               int               `json:"files"`
	Directories         int               `json:"directories"`
	Other               int               `json:"other"`
	Complete            bool              `json:"complete"`
	Limit               int               `json:"limit"`
	CapturedAt          time.Time         `json:"captured_at"`
	Instructions        string            `json:"instructions,omitempty"`
	InstructionFiles    []InstructionFile `json:"instruction_files,omitempty"`
	InstructionsProblem string            `json:"instructions_problem,omitempty"`
	raw                 json.RawMessage
}

type InstructionFile struct {
	Path   string `json:"path"`
	Status string `json:"status"`
	Size   int64  `json:"size,omitempty"`
	Limit  int64  `json:"limit,omitempty"`
	Reason string `json:"reason,omitempty"`
	UsedBy string `json:"used_by,omitempty"`
}

func (o *WorkspaceInspection) UnmarshalJSON(data []byte) error {
	type fields WorkspaceInspection
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	if !LabelWorkspace(value.Workspace) || value.CapturedAt.IsZero() || value.Limit < 1 ||
		value.Limit > 4096 || value.Entries < 0 || value.Entries > value.Limit ||
		value.Files < 0 || value.Directories < 0 || value.Other < 0 ||
		value.Files > value.Entries || value.Directories > value.Entries || value.Other > value.Entries ||
		value.Files+value.Directories+value.Other != value.Entries ||
		!value.Complete && value.Entries != value.Limit ||
		value.Kind != "empty" && value.Kind != "existing" ||
		(value.Kind == "empty") != (value.Entries == 0) {
		return fmt.Errorf("%w: invalid bounded workspace observation", ErrProtocol)
	}
	for _, f := range value.InstructionFiles {
		if f.Path == "" || f.Status != "loaded" && f.Status != "partial" && f.Status != "skipped" {
			return fmt.Errorf("%w: invalid instruction file in workspace observation", ErrProtocol)
		}
	}
	*o = WorkspaceInspection(value)
	o.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (o WorkspaceInspection) MarshalJSON() ([]byte, error) {
	if len(o.raw) == 0 {
		return nil, fmt.Errorf("%w: missing original workspace observation", ErrProtocol)
	}
	return o.raw, nil
}
