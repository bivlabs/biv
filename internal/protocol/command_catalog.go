package protocol

type CommandForm struct {
	Name, Arguments, Example string
	Values                   [][]string
}

type CommandSpec struct {
	CLI         CommandForm
	Description string
}

func CommandCatalog() []CommandSpec {
	return []CommandSpec{
		{CLI: CommandForm{Name: "-p", Arguments: "[--json] [REQUEST]", Example: `biv -p "Check this folder"`}, Description: "Run one request from an argument or standard input"},
		{CLI: CommandForm{Name: "-p -c", Arguments: "[--json] REQUEST", Example: `biv -p -c "Check the result"`}, Description: "Continue from the last conversation in this folder"},
		{CLI: CommandForm{Name: "-p --resume", Arguments: "[--json] [RUN]", Example: "biv -p --resume"}, Description: "Resume a held run after a decision"},
		{CLI: CommandForm{Name: "help", Arguments: "[COMMAND]", Example: "biv help run"}, Description: "Show the commands, or how to use one"},
		{CLI: CommandForm{Name: "status", Arguments: "[RUN]", Example: "biv status"}, Description: "Inspect a run by ID; without an ID, list runs"},
		{CLI: CommandForm{Name: "draft", Arguments: "get|save|clear [FLAGS]", Example: "biv draft get", Values: [][]string{{"get", "save", "clear"}}}, Description: "Read, save or clear a conversation's saved draft"},
		{CLI: CommandForm{Name: "cancel", Arguments: "RUN", Example: "biv cancel run_1"}, Description: "Explicitly stop a run"},
		{CLI: CommandForm{Name: "auth", Arguments: "status|set-key|change|login|logout|claude-code [FLAGS]", Example: "biv auth status", Values: [][]string{{"status", "set-key", "change", "login", "logout", "claude-code"}}}, Description: "Account status, sign-in and private API-key entry"},
		{CLI: CommandForm{Name: "sessions", Arguments: "labels|label|list [FLAGS]", Example: "biv sessions list --came-from cron", Values: [][]string{{"labels", "label", "list"}}}, Description: "Search and label the workspace conversation tree"},
		{CLI: CommandForm{Name: "import", Arguments: "FILE [--workspace DIR]", Example: "biv import session.jsonl"}, Description: "Import a session exported as jsonl as a new session; the CLI prints its ID"},
		{CLI: CommandForm{Name: "plan", Arguments: "[FLAGS]", Example: "biv plan --provider openai --auth api-key --model MODEL --prompt 'Inspect tests'"}, Description: "Submit a read-only prompt; CLI supports --image PATH"},
		{CLI: CommandForm{Name: "run", Arguments: "[FLAGS]", Example: "biv run --provider openai --auth oauth --model MODEL --prompt 'Fix tests'"}, Description: "Build with workspace write/exec defaults; CLI supports --image PATH"},
		{CLI: CommandForm{Name: "intent", Arguments: "inspect|list|get|change|compare [ARGS]", Example: "biv intent list", Values: [][]string{{"inspect", "list", "get", "change", "compare"}}}, Description: "Recorded intents: original, definition, criteria, revisions and the run pin"},
		{CLI: CommandForm{Name: "goal", Arguments: "create|list|get|change|events|result [ARGS]", Example: "biv goal list", Values: [][]string{{"create", "list", "get", "change", "events", "result"}}}, Description: "Durable goals: state, stage, intent, budgets, holds; explicit pause, resume and stop"},
		{CLI: CommandForm{Name: "memory", Arguments: "list|get|history|source|change|extract|forget|restore|erase [FLAGS]", Example: "biv memory list", Values: [][]string{{"list", "get", "history", "source", "change", "extract", "forget", "restore", "erase"}}}, Description: "Inspect memory and sources, with revision-bound corrections, extraction, forgetting and erasure"},
		{CLI: CommandForm{Name: "review", Arguments: "[--check SEQUENCE] RUN", Example: "biv review run_1"}, Description: "Review changes and recorded checks"},
		{CLI: CommandForm{Name: "skills", Arguments: "list|get|check|reload [FLAGS]", Example: "biv skills check", Values: [][]string{{"list", "get", "check", "reload"}}}, Description: "Inspect skill revisions, discovery, compatibility and explicit roots"},
		{CLI: CommandForm{Name: "lsp", Arguments: "list|status|query|review|decide [ARGS]", Example: "biv lsp list", Values: [][]string{{"list", "status", "query", "review", "decide"}}}, Description: "Language servers and source queries"},
		{CLI: CommandForm{Name: "approvals", Arguments: "list|decide [ARGS]", Example: "biv approvals list run_1", Values: [][]string{{"list", "decide"}}}, Description: "Decide exact pending actions"},
		{CLI: CommandForm{Name: "questions", Arguments: "list|answer [ARGS]", Example: "biv questions list run_1", Values: [][]string{{"list", "answer"}}}, Description: "Answer structured questions without granting permissions"},
		{CLI: CommandForm{Name: "answer", Arguments: "RUN --question ID [--choice ID]... [--text TEXT] [--skip] [--output json]", Example: "biv answer run_1 --question question_1 --choice html"}, Description: "Answer a run's pending question by ID; the sequence and digest are read from the run"},
		{CLI: CommandForm{Name: "diagnostics", Arguments: "RUN [--out DIR] [--json]", Example: "biv diagnostics run_1"}, Description: "Save a finished run's log, failure details and input size to a private local file"},
		{CLI: CommandForm{Name: "reminders", Arguments: "--session ID [--since TIME]", Example: "biv reminders --session thread_1"}, Description: "Print as JSON what a conversation's reminders did while you were away, with repeated failures and recoveries counted"},
		{CLI: CommandForm{Name: "queue", Arguments: "get|change|events [FLAGS]", Example: "biv queue get --session session_1", Values: [][]string{{"get", "change", "events"}}}, Description: "Durable follow-up work"},
		{CLI: CommandForm{Name: "secret", Arguments: "prompt PROCESS | status PROCESS REQUEST", Example: "biv secret prompt process_1", Values: [][]string{{"prompt", "status"}}}, Description: "Private PTY input; CLI inspects metadata only; values are never saved or retried"},
		{CLI: CommandForm{Name: "compare", Arguments: "LEFT_RUN RIGHT_RUN", Example: "biv compare run_1 run_2"}, Description: "Compare a branch with its source"},
		{CLI: CommandForm{Name: "terminal", Arguments: "PROCESS", Example: "biv terminal process_1"}, Description: "Attach to a core PTY; Ctrl-] detaches without cancelling"},
		{CLI: CommandForm{Name: "graph", Arguments: "submit|list|status|cancel [ARGS]", Example: "biv graph list run_1", Values: [][]string{{"submit", "list", "status", "cancel"}}}, Description: "Dependency graph status and actions"},
		{CLI: CommandForm{Name: "models", Arguments: "slots|default [set]", Example: "biv models slots", Values: [][]string{{"slots", "default"}, {"set"}}}, Description: "Read or set the model slots and the pinned default; set takes the engine's JSON piped on stdin"},
		{CLI: CommandForm{Name: "usage", Arguments: "[--all|--workspace PATH]", Example: "biv usage"}, Description: "Retained usage with reported and unknown counters"},
		{CLI: CommandForm{Name: "resources", Arguments: "[--workspace PATH]", Example: "biv resources"}, Description: "Core machine resource observations"},
		{CLI: CommandForm{Name: "--version", Example: "biv --version"}, Description: "Show the local Biv build identity without contacting a runtime"},
		{CLI: CommandForm{Name: "setup", Arguments: "[--biv-core PATH] [--data-dir DIR] [--no-input] [--repair | --sign-in] [--login-start on|off] [--json]", Example: "biv setup"}, Description: "Get ready for your first task, restore missing parts or finish signing in"},
		{CLI: CommandForm{Name: "restore", Arguments: "[--json] FILE", Example: "biv restore biv-backup.tar.gz"}, Description: "Bring back a backup Biv Core made; anything you changed since is kept"},
		{CLI: CommandForm{Name: "doctor", Arguments: "[--json] [--workspace PATH] [--features LIST]", Example: "biv doctor --features skills,lsp"}, Description: "Inspect local and selected core diagnostics without starting or repairing services"},
		{CLI: CommandForm{Name: "config", Arguments: "show", Example: "biv config show", Values: [][]string{{"show"}}}, Description: "Show effective public client configuration offline"},
		{CLI: CommandForm{Name: "completion", Arguments: "bash|zsh|fish", Example: "biv completion bash", Values: [][]string{{"bash", "zsh", "fish"}}}, Description: "Generate offline shell completion; browsing never submits"},
		{CLI: CommandForm{Name: "attach", Arguments: "[--after N] RUN", Example: "biv attach --after 0 run_1"}, Description: "Replay and follow events; interruption only disconnects"},
		{CLI: CommandForm{Name: "steer", Arguments: "[--text TEXT|--stdin] RUN", Example: "biv steer --text 'Focus on tests' run_1"}, Description: "Queue an instruction for a safe execution boundary"},
		{CLI: CommandForm{Name: "plan show", Arguments: "RUN", Example: "biv plan show run_1"}, Description: "Read a completed plan proposal and its source"},
		{CLI: CommandForm{Name: "accept", Arguments: "--review-sequence N RUN", Example: "biv accept --review-sequence 5 run_1"}, Description: "Explicitly accept a review if its observed target is unchanged"},
		{CLI: CommandForm{Name: "proposals", Arguments: "list|collect RUN | inbox [--output text|json] | choose|leave KEY", Example: "biv proposals inbox", Values: [][]string{{"list", "collect", "inbox", "choose", "leave"}}}, Description: "Retain separate out-of-scope findings without starting work; read this workspace's inbox and choose or leave an idea"},
	}
}
