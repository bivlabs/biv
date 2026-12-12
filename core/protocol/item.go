package protocol

type ItemKind string

const (
	ItemMessage  ItemKind = "message"
	ItemThinking ItemKind = "thinking"
	ItemTool     ItemKind = "tool"
	ItemEvidence ItemKind = "evidence"
	ItemPlan     ItemKind = "plan"
	ItemApproval ItemKind = "approval"
	ItemQuestion ItemKind = "question"
	ItemNotice   ItemKind = "notice"
	ItemError    ItemKind = "error"
	ItemPart     ItemKind = "part"
)

type ItemState string

const (
	ItemRunning       ItemState = "running"
	ItemCompleted     ItemState = "completed"
	ItemFailed        ItemState = "failed"
	ItemResultUnknown ItemState = "result_unknown"
)

type Role string

const (
	RoleUser Role = "user"
	RoleBiv  Role = "biv"
)

type Display struct {
	Title   string `json:"title"`
	Doing   string `json:"doing,omitempty"`
	Done    string `json:"done,omitempty"`
	Summary string `json:"summary,omitempty"`
	Next    string `json:"next,omitempty"`
}

type ItemDetail struct {
	Answer      *AnswerDetail   `json:"answer,omitempty"`
	Check       *CheckDetail    `json:"check,omitempty"`
	Edit        *EditDetail     `json:"edit,omitempty"`
	Plan        *PlanDetail     `json:"plan,omitempty"`
	Part        *PartDetail     `json:"part,omitempty"`
	Evidence    *EvidenceDetail `json:"evidence,omitempty"`
	Notice      *NoticeDetail   `json:"notice,omitempty"`
	Tool        string          `json:"tool,omitempty"`
	Command     string          `json:"command,omitempty"`
	Paths       []string        `json:"paths,omitempty"`
	ExitCode    *int            `json:"exit_code,omitempty"`
	Output      string          `json:"output,omitempty"`
	Interpreter string          `json:"interpreter,omitempty"`
	Blobs       []BlobRef       `json:"blobs,omitempty"`
	OutputRef   BlobRef         `json:"output_ref,omitempty"`

	Extension    *ExtensionNotice `json:"extension,omitempty"`
	Computer     *ComputerNotice  `json:"computer,omitempty"`
	PlanPage     *PlanPageNotice  `json:"plan_page,omitempty"`
	Route        *RouteReport     `json:"route,omitempty"`
	Trial        *TrialDetail     `json:"trial,omitempty"`
	TrialPick    *TrialPickDetail `json:"trial_pick,omitempty"`
	PicturesKept *PicturesKept    `json:"pictures_kept,omitempty"`
	MemoryUsed   *MemoryUsed      `json:"memory_used,omitempty"`
}

type PicturesKept struct {
	Count int `json:"count"`
}

type MemoryUsed struct {
	Count int `json:"count"`
}

type AnswerDetail struct {
	Labels    []string `json:"labels,omitempty"`
	Text      string   `json:"text,omitempty"`
	LeftToBiv bool     `json:"left_to_biv,omitempty"`
}

type CheckDetail struct {
	Size   string `json:"size,omitempty" wirevalues:"[\"desktop\",\"mobile\"]"`
	Errors *int   `json:"errors,omitempty"`
	Again  bool   `json:"again,omitempty"`
	Kind   string `json:"kind,omitempty" wirevalues:"[\"keyboard\"]"`
	Missed bool   `json:"missed,omitempty"`
}

type EditDetail struct {
	Old string `json:"old"`
	New string `json:"new"`
}

type Item struct {
	ID         ItemID      `json:"id"`
	Turn       TurnID      `json:"turn"`
	Kind       ItemKind    `json:"kind"`
	State      ItemState   `json:"state"`
	Superseded bool        `json:"superseded,omitempty"`
	Role       Role        `json:"role,omitempty"`
	Text       string      `json:"text,omitempty"`
	Display    Display     `json:"display"`
	Detail     *ItemDetail `json:"detail,omitempty"`
	Open       *ItemOpen   `json:"open,omitempty"`
	TextRef    BlobRef     `json:"text_ref,omitempty"`
	DetailRef  BlobRef     `json:"detail_ref,omitempty"`
}

type ItemOpen struct {
	Kind string `json:"kind" wirevalues:"[\"page\",\"image\",\"pdf\",\"text\"]"`
}

type ItemChanged struct {
	Change
	Item Item `json:"item"`
}

type ItemDelta struct {
	Change
	SeqFrom uint64 `json:"seq_from,omitempty"`
	Turn    TurnID `json:"turn"`
	Item    ItemID `json:"item"`
	Text    string `json:"text,omitempty"`
	Output  string `json:"output,omitempty"`
}
