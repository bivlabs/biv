package protocol

import (
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type (
	ThreadID string
	TurnID   string
	ItemID   string
)

type Thread struct {
	ID            ThreadID  `json:"id"`
	Workspace     string    `json:"workspace"`
	Title         string    `json:"title,omitempty"`
	Name          string    `json:"name,omitempty"`
	Origin        string    `json:"origin,omitempty"`
	Turns         int       `json:"turns"`
	LastState     TurnState `json:"last_state,omitempty" wirevalues:"[\"running\",\"waiting\",\"completed\",\"stopped\",\"failed\"]"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
	RemoveOnLeave bool      `json:"remove_on_leave,omitempty"`
}

type TurnState string

const (
	TurnRunning   TurnState = "running"
	TurnWaiting   TurnState = "waiting"
	TurnCompleted TurnState = "completed"
	TurnStopped   TurnState = "stopped"
	TurnFailed    TurnState = "failed"
)

type Turn struct {
	ID        TurnID     `json:"id"`
	Thread    ThreadID   `json:"thread"`
	State     TurnState  `json:"state"`
	Provider  string     `json:"provider,omitempty"`
	Display   Display    `json:"display"`
	Items     []Item     `json:"items,omitempty"`
	StartedAt time.Time  `json:"started_at"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
}

type Attendance string

const (
	Attended   Attendance = "attended"
	Unattended Attendance = "unattended"
)

const AttendanceSeparator = "-"

func (a *Attendance) UnmarshalJSON(data []byte) error {
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	switch Attendance(value) {
	case Attended, Unattended:
		*a = Attendance(value)
		return nil
	default:
		return errors.New("invalid attendance declaration")
	}
}

type ThreadStartParams struct {
	RequestKey    string     `json:"request_key"`
	Workspace     string     `json:"workspace"`
	Attendance    Attendance `json:"attendance,omitempty" wirevalues:"[\"attended\",\"unattended\"]"`
	RemoveOnLeave bool       `json:"remove_on_leave,omitempty"`
}

type ThreadResult struct {
	Thread Thread `json:"thread"`
}

type ThreadListParams struct {
	Workspace string `json:"workspace,omitempty"`
	Cursor    string `json:"cursor,omitempty"`
	Limit     int    `json:"limit,omitempty"`
	Name      string `json:"name,omitempty"`
	Origin    string `json:"origin,omitempty"`
}

func ValidRunWords(s string) bool {
	return validLine(s, 120)
}

const MaxTurnInstruction = 1000

func ValidTurnInstruction(s string) bool {
	return validLine(s, MaxTurnInstruction)
}

func validLine(s string, most int) bool {
	return s != "" && utf8.ValidString(s) && utf8.RuneCountInString(s) <= most &&
		strings.TrimSpace(s) == s && strings.IndexFunc(s, unicode.IsControl) < 0
}

type ThreadListResult struct {
	Threads []Thread `json:"threads"`
	Next    string   `json:"next,omitempty"`
}

type ThreadReadParams struct {
	Thread ThreadID `json:"thread"`
	Cursor string   `json:"cursor,omitempty"`
	Limit  int      `json:"limit,omitempty"`
}

type ThreadReadResult struct {
	Thread Thread `json:"thread"`
	Turns  []Turn `json:"turns"`
	Next   string `json:"next,omitempty"`
}

type ThreadForkParams struct {
	RequestKey    string     `json:"request_key"`
	Thread        ThreadID   `json:"thread"`
	AfterTurn     TurnID     `json:"after_turn"`
	Attendance    Attendance `json:"attendance,omitempty" wirevalues:"[\"attended\",\"unattended\"]"`
	Workspace     string     `json:"workspace,omitempty"`
	RemoveOnLeave bool       `json:"remove_on_leave,omitempty"`
}

type ThreadLeaveParams struct {
	Thread ThreadID `json:"thread"`
}

type ThreadLeaveResult struct {
	Removed bool `json:"removed"`
}

const ThreadMovedLimit = 20

type ThreadMovedParams struct {
	Workspace string `json:"workspace"`
}

type ThreadMovedResult struct {
	Threads []Thread `json:"threads"`
}

type ExportFormat string

const ExportReadable ExportFormat = "readable"

type ThreadExportParams struct {
	Thread ThreadID     `json:"thread"`
	Format ExportFormat `json:"format,omitempty" wirevalues:"[\"readable\"]"`
}

type ThreadExportResult struct {
	Blob   BlobRef       `json:"blob"`
	Masked *ExportMasked `json:"masked,omitempty"`
}

type ExportMasked struct {
	Secrets   int `json:"secrets"`
	HomePaths int `json:"home_paths"`
}

type ThreadPathsParams struct {
	Thread ThreadID `json:"thread"`
	Query  string   `json:"query"`
	Limit  int      `json:"limit,omitempty"`
}

type ThreadPathsResult struct {
	Paths []ThreadPath `json:"paths"`
}

type ThreadPath struct {
	Path string `json:"path"`
	Dir  bool   `json:"dir,omitempty"`
}

const ThreadSearchLimit = 20

type ThreadSearchParams struct {
	Query     string `json:"query"`
	Workspace string `json:"workspace,omitempty"`
	Limit     int    `json:"limit,omitempty"`
}

type ThreadSearchResult struct {
	Matches  []ThreadMatch `json:"matches"`
	Complete bool          `json:"complete"`
}

type ThreadMatch struct {
	Thread  ThreadID  `json:"thread"`
	Turn    TurnID    `json:"turn"`
	Role    string    `json:"role" wirevalues:"[\"user\",\"assistant\"]"`
	Time    time.Time `json:"time"`
	Excerpt string    `json:"excerpt"`
}

type ThreadUpdated struct {
	Change
	Thread Thread `json:"thread"`
}

type ThreadRemovedState string

const (
	ThreadRemovedRemoved  ThreadRemovedState = "removed"
	ThreadRemovedRestored ThreadRemovedState = "restored"
	ThreadRemovedDeleted  ThreadRemovedState = "deleted"
)

type ThreadRemoved struct {
	Change
	Thread ThreadID           `json:"thread"`
	State  ThreadRemovedState `json:"state,omitempty" wirevalues:"[\"removed\",\"restored\",\"deleted\"]"`
	Title  string             `json:"title,omitempty"`
	Until  *time.Time         `json:"until,omitempty"`
}

type TurnStartParams struct {
	InputSource InputSource  `json:"input_source,omitempty" wirevalues:"[\"typed\",\"pasted\"]"`
	RequestKey  string       `json:"request_key"`
	Thread      ThreadID     `json:"thread"`
	Text        string       `json:"text"`
	Attachments []BlobRef    `json:"attachments,omitempty"`
	Loop        LoopRequest  `json:"loop,omitzero"`
	Attendance  Attendance   `json:"attendance,omitempty" wirevalues:"[\"attended\",\"unattended\"]"`
	Options     *TurnOptions `json:"options,omitempty"`
}

type TurnOptions struct {
	SkillsOff     []string `json:"skills_off,omitempty"`
	Name          string   `json:"name,omitempty"`
	Origin        string   `json:"origin,omitempty"`
	Tools         []string `json:"tools,omitempty"`
	NoTools       bool     `json:"no_tools,omitempty"`
	ToolsOff      []string `json:"tools_off,omitempty"`
	Mode          string   `json:"mode,omitempty" wirevalues:"[\"plan\",\"go\"]"`
	Instruction   string   `json:"instruction,omitempty"`
	ExecutionPath *string  `json:"execution_path,omitempty"`
}

const (
	TurnModePlan = "plan"
	TurnModeGo   = "go"
)

const (
	ToolGroupChanges = "changes"
	ToolGroupBrowser = "browser"
	ToolGroupWeb     = "web"
	ToolGroupOutside = "outside"
)

func ToolGroup(s string) bool {
	return s == ToolGroupChanges || s == ToolGroupBrowser || s == ToolGroupWeb || s == ToolGroupOutside
}

const MaxTurnTools = 64

const MaxExecutionPath = 32 << 10

func ValidExecutionPath(s string) bool {
	return len(s) <= MaxExecutionPath && !strings.ContainsAny(s, "\x00\r\n")
}

func ValidToolName(s string) bool {
	return s != "" && len(s) <= 64 && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-')
	}) < 0
}

type TurnResult struct {
	Turn        Turn   `json:"turn"`
	MemoryErase string `json:"memory_erase,omitempty" wirevalues:"[\"user\",\"workspace\",\"all\"]"`
	MemoryList  string `json:"memory_list,omitempty" wirevalues:"[\"user\",\"workspace\",\"all\"]"`
}

type TurnStopParams struct {
	RequestKey string `json:"request_key"`
	Turn       TurnID `json:"turn"`
}

type TurnSteerParams struct {
	InputSource InputSource `json:"input_source,omitempty" wirevalues:"[\"typed\",\"pasted\"]"`
	RequestKey  string      `json:"request_key"`
	Turn        TurnID      `json:"turn"`
	Text        string      `json:"text"`
}

type SteerDelivery string

const (
	SteerDelivered SteerDelivery = "delivered"
	SteerNotTaken  SteerDelivery = "not_taken"
	SteerNotNow    SteerDelivery = "not_now"
)

type TurnChanged struct {
	Change
	Turn Turn `json:"turn"`
}
