package protocol

type Group string

const (
	GroupSession   Group = "session"
	GroupThread    Group = "thread"
	GroupTurn      Group = "turn"
	GroupItem      Group = "item"
	GroupApproval  Group = "approval"
	GroupGoal      Group = "goal"
	GroupProcess   Group = "process"
	GroupMemory    Group = "memory"
	GroupAccount   Group = "account"
	GroupExtension Group = "extension"
	GroupPreview   Group = "preview"
	GroupAdmin     Group = "admin"
)

var GroupPrefixes = map[Group][]string{
	GroupSession:   {"session", "blob", "request", "settings"},
	GroupThread:    {"thread"},
	GroupTurn:      {"turn"},
	GroupItem:      {"item"},
	GroupApproval:  {"approval", "question"},
	GroupGoal:      {"goal", "task"},
	GroupProcess:   {"process"},
	GroupMemory:    {"memory"},
	GroupAccount:   {"model", "quota", "auth"},
	GroupExtension: {"extension"},
	GroupPreview:   {"preview", "computer"},
	GroupAdmin:     {"admin"},
}

type MethodKind int

const (
	Request MethodKind = iota + 1
	EngineNotification
	ScreenNotification
)

type Spec struct {
	Name      string
	Group     Group
	Kind      MethodKind
	Droppable bool
	Params    any
	Result    any
}

func req(name string, g Group, params, result any) Spec {
	return Spec{Name: name, Group: g, Kind: Request, Params: params, Result: result}
}

func note(name string, g Group, params any) Spec {
	return Spec{Name: name, Group: g, Kind: EngineNotification, Params: params}
}

var Methods = []Spec{
	req("session/initialize", GroupSession, InitializeParams{}, InitializeResult{}),
	req("session/attach", GroupSession, AttachParams{}, AttachResult{}),
	req("blob/read", GroupSession, BlobReadParams{}, BlobReadResult{}),
	req(ItemTimesMethod, GroupSession, ItemTimesParams{}, ItemTimesResult{}),
	req(FolderStopMethod, GroupSession, FolderStopParams{}, FolderStopResult{}),
	req("blob/upload", GroupSession, BlobUploadParams{}, BlobUploadResult{}),
	req("settings/language", GroupSession, SettingsLanguageParams{}, Empty{}),
	note("settings/updated", GroupSession, SettingsUpdated{}),
	{Name: "request/cancel", Group: GroupSession, Kind: ScreenNotification, Params: CancelParams{}},
	note("request/progress", GroupSession, ProgressParams{}),

	req("thread/start", GroupThread, ThreadStartParams{}, ThreadResult{}),
	req("thread/list", GroupThread, ThreadListParams{}, ThreadListResult{}),
	req("thread/read", GroupThread, ThreadReadParams{}, ThreadReadResult{}),
	req("thread/fork", GroupThread, ThreadForkParams{}, ThreadResult{}),
	req("thread/export", GroupThread, ThreadExportParams{}, ThreadExportResult{}),
	req("thread/paths", GroupThread, ThreadPathsParams{}, ThreadPathsResult{}),
	req("thread/search", GroupThread, ThreadSearchParams{}, ThreadSearchResult{}),
	req(ThreadRemindersMethod, GroupThread, ThreadRemindersParams{}, ThreadRemindersResult{}),
	req("thread/moved", GroupThread, ThreadMovedParams{}, ThreadMovedResult{}),
	req("thread/leave", GroupThread, ThreadLeaveParams{}, ThreadLeaveResult{}),
	req(ThreadRouteMethod, GroupThread, ThreadRouteParams{}, ThreadRouteResult{Plan: RoutePlanAuto}),
	note("thread/updated", GroupThread, ThreadUpdated{}),
	note("thread/removed", GroupThread, ThreadRemoved{}),

	req("turn/start", GroupTurn, TurnStartParams{}, TurnResult{}),
	req("turn/stop", GroupTurn, TurnStopParams{}, TurnResult{}),
	req(TurnResumeMethod, GroupTurn, TurnResumeParams{Mode: ResumeObserve}, TurnResumeResult{}),
	req(TurnReceiptMethod, GroupTurn, TurnResumeParams{Mode: ResumeObserve}, TurnReceipt{RunReceipt: RunReceipt{Outcome: RunDone}}),
	req(TurnDiagnosticsMethod, GroupTurn, TurnDiagnosticsParams{}, TurnDiagnostics{}),
	req("turn/steer", GroupTurn, TurnSteerParams{}, Empty{}),
	note("turn/started", GroupTurn, TurnChanged{}),
	note("turn/completed", GroupTurn, TurnChanged{}),

	note("item/started", GroupItem, ItemChanged{}),
	note("item/updated", GroupItem, ItemChanged{}),
	{Name: "item/delta", Group: GroupItem, Kind: EngineNotification, Droppable: true, Params: ItemDelta{}},
	note("item/completed", GroupItem, ItemChanged{}),

	req("approval/decide", GroupApproval, ApprovalDecideParams{}, ApprovalResult{}),
	req("approval/pair", GroupApproval, ApprovalPairParams{}, ApprovalPairResult{}),
	req("approval/decideProtected", GroupApproval, ApprovalDecideParams{}, ApprovalResult{}),
	note("approval/requested", GroupApproval, ApprovalChanged{}),
	note("approval/resolved", GroupApproval, ApprovalChanged{}),
	req("question/answer", GroupApproval, QuestionAnswerParams{}, QuestionResult{}),
	note("question/requested", GroupApproval, QuestionChanged{}),
	note("question/answered", GroupApproval, QuestionChanged{}),

	req("process/cleanup", GroupProcess, ProcessCleanupParams{}, ProcessListResult{}),
	req(ProcessFitMethod, GroupProcess, ProcessFitParams{}, Empty{}),

	req("memory/listNotes", GroupMemory, MemoryControlRef{Scope: "user"}, MemoryControlList{}),
	req("memory/listRemembered", GroupMemory, MemoryControlRef{Scope: "user"}, MemoryControlList{}),
	req("memory/saveNote", GroupMemory, MemoryControlChange{MemoryControlRef: MemoryControlRef{Scope: "user"}}, MemoryControlNote{}),
	req("memory/correctNote", GroupMemory, MemoryControlChange{MemoryControlRef: MemoryControlRef{Scope: "user"}}, MemoryControlNote{}),
	req("memory/forgetNote", GroupMemory, MemoryControlForget{MemoryControlRef: MemoryControlRef{Scope: "user"}}, MemoryControlNote{}),
	req("memory/restoreNote", GroupMemory, MemoryControlForget{MemoryControlRef: MemoryControlRef{Scope: "user"}}, MemoryControlNote{}),
	req("memory/keepNote", GroupMemory, MemoryControlForget{MemoryControlRef: MemoryControlRef{Scope: "user"}}, MemoryControlNote{}),
	req("memory/previewErase", GroupMemory, MemoryControlRef{Scope: "user"}, MemoryErasePreview{}),
	req(MemoryEraseConfirmMethod, GroupMemory, MemoryEraseConfirmation{}, MemoryEraseOutcome{}),

	req("model/list", GroupAccount, Empty{}, ModelListResult{}),
	req("model/select", GroupAccount, ModelSelectParams{}, ModelListResult{}),
	req("quota/read", GroupAccount, Empty{}, QuotaResult{}),
	note("quota/updated", GroupAccount, QuotaChanged{}),
	req("quota/usage", GroupAccount, UsageReadParams{}, UsageReadResult{}),
	req("auth/status", GroupAccount, Empty{}, AuthStatusResult{}),
	req("auth/login", GroupAccount, AuthLoginParams{}, AuthLoginResult{}),
	req("auth/cancel", GroupAccount, AuthCancelParams{}, Empty{}),
	req("auth/logout", GroupAccount, AuthLogoutParams{}, AuthStatusResult{}),
	note("auth/updated", GroupAccount, AuthChanged{}),

	req("preview/open", GroupPreview, PreviewOpenParams{}, Empty{}),
	req("computer/status", GroupPreview, Empty{}, ComputerResult{}),
	req("computer/pause", GroupPreview, ComputerPauseParams{}, ComputerResult{}),
	note("computer/updated", GroupPreview, ComputerChanged{}),

	req("admin/diagnostics", GroupAdmin, DiagnosticsParams{}, DiagnosticsResult{}),
	req("admin/recovery", GroupAdmin, Empty{}, RecoveryResult{}),
	req("admin/shutdown", GroupAdmin, Empty{}, Empty{}),
}

func Lookup(name string) (Spec, bool) {
	for _, s := range Methods {
		if s.Name == name {
			return s, true
		}
	}
	return Spec{}, false
}
