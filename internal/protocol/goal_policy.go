package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const GoalIntentFence = "```biv-intent"
const GoalChecksFence = "```biv-checks"

type GoalRequiredCheck struct {
	StepID string   `json:"step_id"`
	Argv   []string `json:"argv"`
	Cwd    string   `json:"cwd"`
}

type GoalCheckpoint struct {
	Version           int                   `json:"version"`
	Stage             string                `json:"stage"`
	Intent            IntentReference       `json:"intent"`
	Intake            *IntentEvidenceRef    `json:"intake,omitempty"`
	IssuedAt          uint64                `json:"issued_at"`
	PreviousOperation string                `json:"previous_operation,omitempty"`
	ExpectedKind      string                `json:"expected_kind"`
	Plan              *GoalReceiptReference `json:"plan,omitempty"`
	Work              *WorkSelection        `json:"work,omitempty"`
	Checks            []GoalRequiredCheck   `json:"checks,omitempty"`
	Build             *IntentEvidenceRef    `json:"build,omitempty"`
	Review            *ReviewReference      `json:"review,omitempty"`
	ReviewReceipt     *GoalReceiptReference `json:"review_receipt,omitempty"`
	SelectedChecks    []CheckRef            `json:"selected_checks,omitempty"`
	EngineChecks      bool                  `json:"engine_checks,omitempty"`
	CheckRun          *IntentEvidenceRef    `json:"check_run,omitempty"`
	NotesSeen         uint64                `json:"notes_seen,omitempty"`
	Consult           *GoalConsult          `json:"consult,omitempty"`
	Comparison        string                `json:"comparison_run_id,omitempty"`
	DefinitionSHA256  string                `json:"definition_sha256,omitempty"`
	RepairReason      string                `json:"repair_reason,omitempty"`
	SavedResult       *GoalOperationResult  `json:"saved_result,omitempty"`
	SavedDefinition   *IntentReference      `json:"saved_definition,omitempty"`
	Acceptance        *GoalReceiptReference `json:"acceptance,omitempty"`
	MemoryTargets     []GoalMemoryTarget    `json:"memory_targets,omitempty"`
	MemorySources     []MemorySource        `json:"memory_sources,omitempty"`
	Memory            *GoalMemoryReport     `json:"memory,omitempty"`
	Lead              bool                  `json:"lead,omitempty"`
	BatchStep         string                `json:"batch_step,omitempty"`
	BatchChecks       []IntentEvidenceRef   `json:"batch_checks,omitempty"`
	Graphs            bool                  `json:"graphs,omitempty"`
	LeadRuns          []string              `json:"lead_runs,omitempty"`
	WriteScopes       bool                  `json:"write_scopes,omitempty"`
	CheckReruns       int                   `json:"check_reruns,omitempty"`
	CheckNote         string                `json:"check_note,omitempty"`
	AgreementRecall   string                `json:"agreement_recall,omitempty"`
	MemoryGates       bool                  `json:"memory_gates,omitempty"`
	DetourReturn      bool                  `json:"detour_return,omitempty"`
	DetourRestated    bool                  `json:"detour_restated,omitempty"`
	RepairConsult     bool                  `json:"repair_consult,omitempty"`
	PendingRepair     *GoalPendingRepair    `json:"pending_repair,omitempty"`
	AAR               bool                  `json:"aar,omitempty"`
	AARHold           *GoalAARHold          `json:"aar_hold,omitempty"`
	AARSelfTargets    bool                  `json:"aar_self_targets,omitempty"`
}

type GoalPendingRepair struct {
	Reason string     `json:"reason"`
	Failed []CheckRef `json:"failed_checks,omitempty"`
}

type GoalConsult struct {
	Stage    string               `json:"stage"`
	Expected string               `json:"expected_kind"`
	Result   *GoalOperationResult `json:"result"`
	Notes    uint64               `json:"notes"`
}

const RelayFence = "```biv-relay"

const (
	RelayNotesHeader    = "The user wrote during the relay (data, in order):\n"
	RelayNotesSeparator = "\n---\n"
)

type RelayDecision struct {
	Version int    `json:"version"`
	Action  string `json:"action"`
	Reason  string `json:"reason"`
}

func RelayConsultInstructions() string {
	return " The user wrote to you during the relay. Read the note against the pinned intent and the work so far, " +
		"and answer the user in a few sentences, in the user's language. Then end with exactly one " + RelayFence +
		` block: {"version":1,"action":"continue","reason":"..."}. ` +
		"Use continue when the note needs no change to the agreed work; repair when it asks for a correction inside the agreed intent, " +
		"with the correction for Work as the reason; hold when it asks for something beyond the agreed intent, " +
		"needs a decision only the user can make, or asks to stop, with why as the reason. Do not modify files or execute commands."
}

func ParseGoalBlock(text, fence string, target any) error {
	lines := strings.Split(text, "\n")
	start, found, block := -1, false, ""
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if line == fence {
			if start >= 0 || found {
				return fmt.Errorf("%w: duplicate %s block", ErrInvalid, fence)
			}
			start = i + 1
		} else if start >= 0 && line == "```" {
			block, start, found = strings.Join(lines[start:i], "\n"), -1, true
		}
	}
	if !found || start >= 0 || len(block) > 64<<10 || !utf8.ValidString(block) {
		return fmt.Errorf("%w: one complete bounded %s block required", ErrInvalid, fence)
	}
	return DecodeGoalJSON([]byte(block), target)
}

func DecodeGoalJSON(data []byte, target any) error {
	keys := json.NewDecoder(strings.NewReader(string(data)))
	keys.UseNumber()
	if err := goalJSONKeys(keys); err != nil {
		return fmt.Errorf("%w: goal JSON: %v", ErrInvalid, err)
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("%w: goal JSON: %v", ErrInvalid, err)
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: one goal JSON object required", ErrInvalid)
	}
	return nil
}

func goalJSONKeys(decoder *json.Decoder) error {
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := map[string]bool{}
		for decoder.More() {
			key, err := decoder.Token()
			if err != nil {
				return err
			}
			name, ok := key.(string)
			if !ok || seen[name] {
				return fmt.Errorf("duplicate object key %q", name)
			}
			seen[name] = true
			if err := goalJSONKeys(decoder); err != nil {
				return err
			}
		}
	case '[':
		for decoder.More() {
			if err := goalJSONKeys(decoder); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("unexpected JSON delimiter")
	}
	_, err = decoder.Token()
	return err
}

func ParseGoalDefinition(text string, original IntentRecord) (json.RawMessage, error) {
	doc, err := ParseIntentDocument(original.Change.Document)
	if err != nil || doc.Definition != nil {
		return nil, fmt.Errorf("%w: only undefined intake may acquire a definition", ErrInvalid)
	}
	var block struct {
		Version    int              `json:"version"`
		Definition IntentDefinition `json:"definition"`
	}
	if err := ParseGoalBlock(text, GoalIntentFence, &block); err != nil {
		return nil, err
	}
	if block.Version != 1 {
		return nil, fmt.Errorf("%w: definition version must be 1", ErrInvalid)
	}
	return original.WithDefinition(block.Definition)
}

func ParseGoalChecks(text string, plan Plan, workspace string) ([]GoalRequiredCheck, error) {
	var block struct {
		Version int                 `json:"version"`
		Checks  []GoalRequiredCheck `json:"checks"`
	}
	if err := ParseGoalBlock(text, GoalChecksFence, &block); err != nil {
		return nil, err
	}
	if block.Version != 1 || len(block.Checks) == 0 || len(block.Checks) > 64 {
		return nil, fmt.Errorf("%w: 1..64 explicit required checks needed", ErrInvalid)
	}
	encoded, err := json.Marshal(block.Checks)
	if err != nil || len(encoded) > 32<<10 {
		return nil, fmt.Errorf("%w: pinned required checks exceed 32 KiB", ErrInvalid)
	}
	required := map[string]bool{}
	for _, step := range plan.Steps {
		if step.Verification {
			required[step.ID] = false
		}
	}
	seen := map[string]bool{}
	for _, check := range block.Checks {
		if _, ok := required[check.StepID]; !ok || len(check.Argv) == 0 || len(check.Argv) > 128 ||
			!filepath.IsAbs(check.Cwd) || filepath.Clean(check.Cwd) != check.Cwd ||
			check.Cwd != workspace {
			return nil, fmt.Errorf("%w: checks must name verification steps and the fixed run_command workspace cwd", ErrInvalid)
		}
		for _, arg := range check.Argv {
			if len(arg) > 8192 || strings.ContainsRune(arg, 0) || !utf8.ValidString(arg) {
				return nil, fmt.Errorf("%w: invalid check argument", ErrInvalid)
			}
		}
		if strings.TrimSpace(check.Argv[0]) == "" {
			return nil, ErrInvalid
		}
		key, _ := json.Marshal(check)
		if seen[string(key)] {
			return nil, fmt.Errorf("%w: duplicate required check", ErrInvalid)
		}
		seen[string(key)], required[check.StepID] = true, true
	}
	for _, present := range required {
		if !present {
			return nil, fmt.Errorf("%w: every verification step requires an explicit command", ErrInvalid)
		}
	}
	return block.Checks, nil
}

func GoalPlanningInstructions() string {
	return ApplicationInstructions("plan") + outcomeCriteriaInstructions +
		" This goal has already authorized automatic plan agreement within its pinned intent and grants. This planning phase always ends with the plan block, whatever the wording of the admitted intent. " +
		"Include at least one verification step. Before the final plan block append exactly one " + GoalChecksFence +
		` block: {"version":1,"checks":[{"step_id":"verification-step-id","argv":["program","arg"],"cwd":"/absolute/workspace"}]}. ` +
		"Cover every verification step with concrete required commands. The cwd must be the exact goal workspace: run_command cannot select a subdirectory. Use command arguments for subdirectory selection. " +
		"These checks are pinned at agreement and cannot be removed by repair. " +
		"Choose the shortest plan that covers the original criteria. Keep readiness and the chosen design concise; reference the original requirements instead of repeating the specification in each step. Do not add generic phases or optional improvements to a bounded task. " +
		"Record readiness and the main design choice before proposing agreement; use admitted workspace observations rather than asking for a path already supplied. " +
		"Commands are proposals, not permission; the core independently holds actions outside its policy."
}

const goalCommandInstructions = " In this goal, run the commands your work needs." +
	" Never take an action reserved for the user: deleting anything outside this task's own files, pushing to a public repository," +
	" deploying, sending messages or data outside (email, chat, uploads, posts), or reading secrets." +
	" When the work needs one of these, stop and report it instead."

func GoalCommandInstructions() string { return goalCommandInstructions }

func RelayPlanInstructions() string {
	return relayPlanBody() + relayPlanPinned + outcomeCriteriaInstructions
}

func AskedForRelayTerms(instructions string) bool {
	return strings.Contains(instructions, relayPlanBody()+relayPlanPinned)
}

const relayPlanPinned = "Once the user starts the plan these checks are pinned and a repair cannot remove them. An answer without a plan has neither block."

func relayPlanBody() string {
	return " When you end with a plan for a change, put two more blocks before the plan block. First, exactly one " + GoalIntentFence +
		` block: {"version":1,"definition":{"objective":"...","scope":[],"exclusions":[],"constraints":[],"criteria":[{"id":"c1","text":"Observable outcome"}]}} ` +
		"stating the original outcome as observable criteria, without widening it. Then exactly one " + GoalChecksFence +
		` block: {"version":1,"checks":[{"step_id":"verification-step-id","argv":["program","arg"],"cwd":"/absolute/workspace"}]}. ` +
		"Include at least one verification step and cover every verification step with concrete commands. The cwd must be the exact workspace; select subdirectories with command arguments. "
}

func GoalIntakeInstructions() string {
	return ApplicationInstructions("plan") + outcomeCriteriaInstructions +
		" The admitted intent has no definition yet. Derive only the definition from its original input and observed context. " +
		"Append one separate " + GoalIntentFence + ` block with {"version":1,"definition":{"objective":"...","scope":[],"exclusions":[],"constraints":[],"criteria":[{"id":"c1","text":"Observable outcome"}]}}. ` +
		"Return the definition only in this phase, not a plan or check manifest. " +
		"Do not turn this Plan phase's read-only restriction into a permanent task constraint; later Work uses independently granted capabilities. " +
		"Do not output replacements for original input, caller, grants or approval. Resolve facts with observation; only consequential missing owner preferences require the question tool."
}
