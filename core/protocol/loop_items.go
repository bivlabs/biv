package protocol

import (
	"strconv"
	"time"
)

type PlanDetail struct {
	Stage    string     `json:"stage,omitempty" wirevalues:"[\"understand\",\"research\",\"plan\",\"build\",\"check\",\"result\"]"`
	Skipped  []string   `json:"skipped,omitempty"`
	Goal     string     `json:"goal,omitempty"`
	ForWhom  string     `json:"for_whom,omitempty"`
	DoneWhen []string   `json:"done_when,omitempty"`
	Page     string     `json:"page,omitempty"`
	Steps    []PlanStep `json:"steps,omitempty"`
}

type PartDetail struct {
	Started time.Time `json:"started"`
}

type PlanStep struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status" wirevalues:"[\"pending\",\"doing\",\"done\",\"dropped\"]"`
}

type EvidenceDetail struct {
	Lines       []EvidenceLine `json:"lines,omitempty"`
	Repair      bool           `json:"repair,omitempty"`
	Commands    []CommandCheck `json:"commands,omitempty"`
	Rendered    bool           `json:"rendered,omitempty"`
	Screenshots []string       `json:"screenshots,omitempty"`
	Gaps        []EvidenceGap  `json:"gaps,omitempty"`
	Files       []string       `json:"files,omitempty"`
	Bytes       *int64         `json:"bytes,omitempty"`
	Sources     []string       `json:"sources,omitempty"`
	Usage       []PlanUsage    `json:"usage,omitempty"`
}

func FileSize(bytes int64) string {
	switch {
	case bytes < 1000:
		return strconv.FormatInt(bytes, 10) + " B"
	case bytes < 1000*1000:
		return strconv.FormatFloat(float64(bytes)/1000, 'f', 1, 64) + " KB"
	default:
		return strconv.FormatFloat(float64(bytes)/1e6, 'f', 1, 64) + " MB"
	}
}

type PlanUsage struct {
	Provider  string             `json:"provider"`
	Windows   []PlanWindowChange `json:"windows"`
	Elsewhere *PlanActivity      `json:"elsewhere,omitempty"`
}

type PlanWindowChange struct {
	Window               string    `json:"window"`
	BeforeUsedPercent    float64   `json:"before_used_percent"`
	AfterUsedPercent     float64   `json:"after_used_percent"`
	ResetsAt             time.Time `json:"resets_at"`
	EstimatedUsedPercent *float64  `json:"estimated_used_percent,omitempty"`
}

type PlanActivity struct {
	Window      string  `json:"window"`
	UsedPercent float64 `json:"used_percent"`
	AgeMS       int64   `json:"age_ms"`
}

type EvidenceLine struct {
	Text string `json:"text"`
	Mark string `json:"mark" wirevalues:"[\"checked\",\"unchecked\",\"failed\"]"`
}

type CommandCheck struct {
	Command  string `json:"command"`
	Result   string `json:"result" wirevalues:"[\"passed\",\"failed\",\"unconfirmed\"]"`
	ExitCode *int   `json:"exit_code,omitempty"`
}

type EvidenceGap struct {
	Code   string `json:"code" wirevalues:"[\"audit_finding\",\"open_todo\",\"missing_check\",\"missing_rendered_look\"]"`
	Detail string `json:"detail,omitempty"`
}

type NoticeDetail struct {
	Kind     string   `json:"kind" wirevalues:"[\"sources\",\"research_waiver\",\"save_point\",\"undo\",\"route_switch\"]"`
	LeftOut  []string `json:"left_out,omitempty"`
	Choices  []string `json:"choices,omitempty"`
	Provider string   `json:"provider,omitempty"`
	Reason   string   `json:"reason,omitempty" wirevalues:"[\"limit\",\"asked\"]"`
}

type PlanPageNotice struct {
	Provider string `json:"provider"`
	Address  string `json:"address"`
}

type ExtensionNotice struct {
	Event      string `json:"event,omitempty"`
	Name       string `json:"name,omitempty"`
	Host       string `json:"host,omitempty"`
	Tool       string `json:"tool,omitempty"`
	CallID     string `json:"call_id,omitempty"`
	Hook       string `json:"hook,omitempty"`
	Version    string `json:"version,omitempty"`
	PromptKind string `json:"prompt_kind,omitempty"`
	Outcome    string `json:"outcome,omitempty"`
}

type ComputerNotice struct {
	Event   string `json:"event"`
	Subject string `json:"subject,omitempty"`
	Outcome string `json:"outcome,omitempty"`
}

type TrialDetail struct {
	Way    string `json:"way"`
	Opened bool   `json:"opened,omitempty"`
}

type TrialPickDetail struct {
	Kept    string `json:"kept"`
	PutAway int    `json:"put_away"`
}
