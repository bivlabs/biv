package progress

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/runstate"
)

var ErrGoalStop = errors.New("goal stop rule")

const (
	GoalStopRepeatedFailure     = "repeated_failure"
	GoalStopNoProgress          = "no_progress"
	GoalStopBeyondIntent        = "beyond_intent"
	GoalStopConsequentialAction = "consequential_action"
	GoalStopPolicyError         = "policy_error"
)

type Progress struct {
	Checkpoints  int              `json:"checkpoints"`
	At           string           `json:"at_operation_id,omitempty"`
	Workspace    string           `json:"workspace_sha256,omitempty"`
	Evidence     string           `json:"evidence_sha256,omitempty"`
	Failed       []Check          `json:"failed_checks,omitempty"`
	Stalled      int              `json:"stalled,omitempty"`
	Advised      []Check          `json:"advised_checks,omitempty"`
	AdviceRuns   []runstate.RunID `json:"advice_runs,omitempty"`
	CheckedAt    time.Time        `json:"checked_at,omitzero"`
	StallAdvised bool             `json:"stall_advised,omitempty"`
	Stop         string           `json:"stop,omitempty"`
}

type Check struct {
	Argv       []string `json:"argv"`
	CWD        string   `json:"cwd"`
	FirstError string   `json:"first_error,omitempty"`
}

func (c Check) Same(other Check) bool {
	return c.CWD == other.CWD && slices.Equal(c.Argv, other.Argv)
}

type Observation struct {
	Workspace string
	Evidence  string
	Failed    []Check
	Advice    []Advice
	At        time.Time
}

type Advice struct {
	Run     runstate.RunID
	Created time.Time
}

func Checkpoint(previous *Progress, at string, seen Observation) (*Progress, error) {
	if previous != nil && at != "" && previous.At == at {
		if previous.Stop != "" {
			return previous, fmt.Errorf("%w: %s awaits operator direction", ErrGoalStop, previous.Stop)
		}
		return previous, nil
	}
	next := &Progress{Checkpoints: 1, At: at, Workspace: seen.Workspace, Evidence: seen.Evidence, Failed: seen.Failed,
		CheckedAt: seen.At}
	var repeated []Check
	if previous != nil {
		next.Advised, next.AdviceRuns = slices.Clone(previous.Advised), slices.Clone(previous.AdviceRuns)
	}
	for _, advice := range seen.Advice {
		if slices.Contains(next.AdviceRuns, advice.Run) {
			return previous, fmt.Errorf("%w: advice run %s was cited by an earlier repair", runstate.ErrInvalid, advice.Run)
		}
		if previous != nil && !advice.Created.After(previous.CheckedAt) {
			return previous, fmt.Errorf("%w: advice run %s started before the previous repair", runstate.ErrInvalid, advice.Run)
		}
		next.AdviceRuns = append(next.AdviceRuns, advice.Run)
	}
	if previous != nil {
		next.Checkpoints = previous.Checkpoints + 1
		if seen.Workspace != "" && seen.Workspace == previous.Workspace && seen.Evidence == previous.Evidence {
			next.Stalled = previous.Stalled + 1
		}
		for _, check := range seen.Failed {
			if slices.ContainsFunc(previous.Failed, check.Same) {
				repeated = append(repeated, check)
			}
		}
	}
	advised := len(repeated) > 0 && len(seen.Advice) > 0 &&
		!slices.ContainsFunc(repeated, func(check Check) bool { return slices.ContainsFunc(next.Advised, check.Same) })
	if advised {
		for _, check := range repeated {
			next.Advised = append(next.Advised, Check{Argv: slices.Clone(check.Argv), CWD: check.CWD})
		}
	}
	next.StallAdvised = previous != nil && previous.StallAdvised && next.Stalled > 0
	stallAdvised := next.Stalled >= 2 && len(seen.Advice) > 0 && !next.StallAdvised
	switch {
	case len(repeated) > 0 && !advised:
		next.Stop = GoalStopRepeatedFailure
		return next, fmt.Errorf("%w: required check %q failed again after a repair; operator direction required",
			ErrGoalStop, strings.Join(repeated[0].Argv, " "))
	case next.Stalled >= 2 && !stallAdvised:
		next.Stop = GoalStopNoProgress
		return next, fmt.Errorf("%w: two checkpoints in a row brought no change and no new evidence; operator direction required", ErrGoalStop)
	}
	next.StallAdvised = next.StallAdvised || stallAdvised
	return next, nil
}

var (
	escapeSequence = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
	filePosition   = regexp.MustCompile(`^\S+\.\w+:\d+(?::\d+)?: \S`)
	errorWord      = regexp.MustCompile(`(?i)error|fail|panic|fatal|undefined|cannot|can't|not found|no such|denied|refused|invalid|exception|mismatch|expected`)
	summaryLine    = regexp.MustCompile(`^(?:FAIL|PASS|ok)(?:\s|$)`)
)

func FirstErrorLine(output []byte) string {
	text := strings.ToValidUTF8(escapeSequence.ReplaceAllString(string(output), ""), "\uFFFD")
	var lines []string
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(strings.Map(func(r rune) rune {
			switch {
			case r == '\t':
				return ' '
			case unicode.IsControl(r):
				return -1
			}
			return r
		}, line))
		if line != "" {
			lines = append(lines, line)
		}
	}
	pick := ""
	for _, line := range lines {
		if filePosition.MatchString(line) {
			pick = line
			break
		}
	}
	if pick == "" {
		for _, line := range lines {
			if errorWord.MatchString(line) && !summaryLine.MatchString(line) {
				pick = line
				break
			}
		}
	}
	if pick == "" && len(lines) > 0 {
		pick = lines[len(lines)-1]
	}
	if utf8.RuneCountInString(pick) > 240 {
		pick = string([]rune(pick)[:239]) + "…"
	}
	return pick
}

type Limits struct {
	Runs        int            `json:"runs"`
	ModelCalls  int            `json:"model_calls"`
	Repairs     int            `json:"repairs"`
	Decisions   int            `json:"decisions"`
	Deadline    time.Time      `json:"deadline"`
	GraphReads  int            `json:"graph_reads,omitempty"`
	GraphWrites int            `json:"graph_writes,omitempty"`
	SlotTasks   map[string]int `json:"slot_tasks,omitempty"`
}

func (b Limits) Validate() error {
	if b.Runs < 1 || b.Runs > 100 || b.ModelCalls < 1 || b.ModelCalls > 1000 ||
		b.Repairs < 0 || b.Repairs > 10 || b.Decisions < 1 || b.Decisions > 256 || b.Deadline.IsZero() ||
		b.GraphReads < 0 || b.GraphReads > 16 || b.GraphWrites < 0 || b.GraphWrites > 8 || len(b.SlotTasks) > 16 {
		return fmt.Errorf("%w: invalid goal limits", runstate.ErrInvalid)
	}
	for slot, tasks := range b.SlotTasks {
		if slot == "" || len(slot) > 32 || tasks < 1 || tasks > 16 {
			return fmt.Errorf("%w: invalid goal limits", runstate.ErrInvalid)
		}
	}
	return nil
}

func PlanResetWait(until *time.Time, now time.Time) time.Duration {
	if until == nil {
		return 15 * time.Minute
	}
	return max(until.Sub(now)+time.Second, time.Second)
}
