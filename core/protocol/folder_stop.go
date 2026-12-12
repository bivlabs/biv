package protocol

const FolderStopMethod = "session/stop_folder"

type FolderStopParams struct {
	Workspace  string `json:"workspace"`
	RequestKey string `json:"request_key"`
}

type FolderStopResult struct {
	Cancelled      []TurnID    `json:"cancelled"`
	Finished       []TurnID    `json:"finished"`
	PausedQueues   []ThreadID  `json:"paused_queues"`
	PausedItems    []string    `json:"paused_items"`
	PausedGoals    []string    `json:"paused_goals"`
	Processes      []ProcessID `json:"processes"`
	EndedProcesses []ProcessID `json:"ended_processes"`
	StoppedCount   int         `json:"stopped_count"`
	FinishedCount  int         `json:"finished_count"`
	PausedCount    int         `json:"paused_count"`
}
