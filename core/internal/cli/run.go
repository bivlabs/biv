package cli

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func (c command) submit(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(c.io.Err)
	name := flags.String("provider", "", "openai or anthropic")
	mode := flags.String("auth", "", "api-key or oauth (never automatically switched)")
	model := flags.String("model", "", "explicit provider model identifier")
	prompt := flags.String("prompt", "", "task text")
	instructions := flags.String("instructions", "", "requesting application's system instructions")
	policy := flags.String("mode", "work", "v1 execution policy: work or plan (read-only)")
	promptStdin := flags.Bool("prompt-stdin", false, "read task text from stdin")
	workspace := flags.String("workspace", ".", "working repository")
	session := flags.String("session", "", "continue an existing session")
	forkRun := flags.String("fork-run", "", "start a new session from this source conversation")
	forkSequence := flags.Uint64("fork-sequence", 0, "exact committed source event cutoff")
	requestID := flags.String("request-id", rand.Text(), "idempotency identifier")
	write := flags.Bool("allow-write", false, "allow workspace file modification for this run")
	execute := flags.Bool("allow-exec", false, "allow trusted local commands (not sandboxed)")
	approvalPolicy := flags.String("approval-policy", "", "granted (default) or ask for each granted file/command/process action")
	detach := flags.Bool("detach", false, "return the run receipt without following events")
	turns := flags.Int("max-turns", 0, "maximum model/tool rounds; 0 sets no round limit (the deadline bounds the run), at most 1000")
	tokens := flags.Int("max-tokens", 4096, "requested output limit; 0 uses the model's maximum (ChatGPT OAuth endpoint does not enforce this field)")
	timeout := flags.Int("timeout", 0, "run deadline in seconds; 0 uses the six-hour engine default, at most 86400")
	retries := flags.Int("retries", 0, "bounded safe model retries, 0..5; no account or model fallback")
	modelLimits := flags.Bool("model-limits", false, "resolve selected-model metadata and enable preflight with verified limits; unknown capacities require an explicit window")
	maxTasks := flags.Int("max-tasks", 0, "maximum descendants for this root run, 1..16")
	taskTurns := flags.Int("task-turns", 0, "shared model/tool turn pool for descendants, 0..256 (0: none); retries stay separately bounded")
	memoryScope := flags.String("memory", "", "opt-in reference scope: user, workspace or all")
	memoryWrite := flags.Bool("allow-memory-write", false, "allow attributed memory updates in work mode; requires --memory")
	cache := flags.String("cache", "", "reuse (default) or provider-default (omit Biv Core cache directives)")
	contextBytes := flags.Int("context-bytes", 0, "core input byte budget (default 4194304, includes tools)")
	contextWindow := flags.Int64("context-window-tokens", 0, "explicit context window for the selected model; enables provider preflight counting (0 keeps legacy checks)")
	contextMargin := flags.Int64("context-margin-tokens", 0, "additional input safety margin; max-tokens is already reserved for output")
	compactAt := flags.Int64("compact-at-tokens", 0, "compact at this input threshold with preflight enabled, otherwise use last reported input plus output; 0 sets no explicit trigger")
	compaction := flags.String("compaction", "", "auto (default: compact near the model window where the route compacts natively) or off")
	compact := flags.Bool("compact", false, "compact existing session history before this task")
	compactionTokens := flags.Int("compaction-max-tokens", 0, "native summary output limit (default 4096; OpenAI compact does not accept a limit)")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if len(flags.Args()) != 0 || (*promptStdin && *prompt != "") {
		return errUsage
	}
	if *promptStdin {
		data, err := io.ReadAll(io.LimitReader(c.io.In, (1<<20)+1))
		if err != nil {
			return err
		}
		*prompt = string(data)
	}
	absolute, err := filepath.Abs(*workspace)
	if err != nil {
		return err
	}
	var fork *core.ForkReference
	if *forkRun != "" || *forkSequence != 0 {
		fork = &core.ForkReference{RunID: core.RunID(*forkRun), Sequence: *forkSequence}
	}
	request, err := core.ParseRequest(core.Request{
		RequestID: *requestID, SessionID: core.SessionID(*session),
		Provider: provider.Name(*name), Auth: provider.AuthMode(*mode), Model: *model,
		Prompt: *prompt, Instructions: *instructions, Workspace: absolute, Mode: *policy, AllowWrite: *write,
		AllowExec: *execute, MaxTurns: *turns, MaxTokens: *tokens, Timeout: *timeout, Cache: provider.CachePolicy(*cache),
		ApprovalPolicy: *approvalPolicy, Fork: fork,
		ContextBytes: *contextBytes, CompactAtTokens: *compactAt, Compact: *compact, CompactionMaxTokens: *compactionTokens, Compaction: *compaction,
		ContextWindowTokens: *contextWindow, ContextMarginTokens: *contextMargin,
		MaxRetries:  *retries,
		ModelLimits: *modelLimits,
		MaxTasks:    *maxTasks, TaskTurns: *taskTurns,
		MemoryScope: *memoryScope, AllowMemoryWrite: *memoryWrite,
		EndProcessesWithRun: true,
	})
	if err != nil {
		return err
	}
	if info, err := os.Stat(absolute); err != nil || !info.IsDir() {
		return core.ErrInvalid
	}
	var run core.Run
	if err := c.client.Call(ctx, http.MethodPost, "/v1/runs", request, &run); err != nil {
		return err
	}
	if err := c.print(run); err != nil || *detach {
		return err
	}
	return c.follow(ctx, run.ID, 0)
}

func (c command) attach(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("attach", flag.ContinueOnError)
	flags.SetOutput(c.io.Err)
	after := flags.Uint64("after", 0, "last received event sequence")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if len(flags.Args()) != 1 {
		return errUsage
	}
	return c.follow(ctx, core.RunID(flags.Args()[0]), *after)
}
