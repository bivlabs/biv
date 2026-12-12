package protocol

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

const RelayLeadFence = "```biv-lead"

type LeadBlock struct {
	Status   string `json:"status"`
	Step     string `json:"step,omitempty"`
	Question string `json:"question,omitempty"`
}

func ParseLeadBlock(text string) (LeadBlock, error) {
	start := strings.LastIndex(text, RelayLeadFence)
	if start < 0 {
		return LeadBlock{}, fmt.Errorf("%w: no %s block", ErrPlan, RelayLeadFence)
	}
	body := text[start+len(RelayLeadFence):]
	end := strings.Index(body, "```")
	if end < 0 {
		return LeadBlock{}, fmt.Errorf("%w: unclosed %s block", ErrPlan, RelayLeadFence)
	}
	var block LeadBlock
	decoder := json.NewDecoder(strings.NewReader(body[:end]))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&block); err != nil {
		return LeadBlock{}, fmt.Errorf("%w: %s block: %v", ErrPlan, RelayLeadFence, err)
	}
	switch {
	case block.Status == "check" && strings.TrimSpace(block.Step) != "" && block.Question == "":
	case block.Status == "done" && block.Step == "" && block.Question == "":
	case block.Status == "ask" && block.Step == "" && strings.TrimSpace(block.Question) != "":
	case block.Status == "continue" && block.Step == "" && block.Question == "":
	default:
		return LeadBlock{}, fmt.Errorf("%w: a %s block is check with a step, done, ask with a question, or continue", ErrPlan, RelayLeadFence)
	}
	return block, nil
}

type LeadSlot struct{ Name, Mode, Use string }

var LeadSlots = []LeadSlot{
	{"engineering", "work", "hard engineering: deep changes, tricky algorithms or performance"},
	{"frontend", "work", "screen code: UI, layout and styling"},
	{"design", "work", "3D and visual design"},
	{"repair", "work", "finding and fixing the cause of a failure"},
	{"documents", "work", "slides, spreadsheets and documents"},
	{"research", "plan", "web research"},
	{"explore", "plan", "reading and searching this code"},
	{"visual-check", "plan", "checking screens or screenshots"},
	{"review", "plan", "reviewing finished work against the intent"},
}

func leadSlotGuide(slots []string) string {
	var work, plan []string
	var roles string
	for _, s := range LeadSlots {
		if !slices.Contains(slots, s.Name) {
			continue
		}
		roles += leadSlotRole(s.Name, s.Mode)
		use := strconv.Quote(s.Name) + " for " + s.Use
		if s.Mode == "work" {
			work = append(work, use)
		} else {
			plan = append(plan, use)
		}
	}
	guide := ""
	if len(work) > 0 {
		guide = " Name the model_slot of Work tasks by the work: " + strings.Join(work, "; ") + "; and \"work\" for the rest."
	}
	if len(plan) > 0 {
		guide += " Name the model_slot of read-only work by the work, still with mode plan and no allow_write or allow_exec: " +
			strings.Join(plan, "; ") + "."
	}
	return guide + roles
}

func leadSlotRole(slot, mode string) string {
	var use, role string
	switch slot {
	case "plan":
		use, role = "resolving complex requirements", "complex-requirements"
	case "engineering":
		use, role = "designing a large system", "system-design"
	case "consult":
		use, role = "the hardest technical consultations", "technical-consult"
	case "repair":
		use, role = "repairing a repeated failure", "repeated-failure"
	case "research":
		use, role = "deep research and cross-checking", "deep-research"
	case "review":
		use, role = "critical final verification", "critical-review"
	default:
		return ""
	}
	return fmt.Sprintf(" Only for %s, keep the native procedure but set these fields exactly: mode %s, model_slot %q, role `%s`.",
		use, mode, slot, role)
}

const RelayWorkersHeader = "The relay's workers (data):\n"

func LeadInstructions(slots []string) string {
	slot := `"plan"`
	if slices.Contains(slots, "light") {
		slot = `"light"`
	}
	var roles string
	if slices.Contains(slots, "plan") {
		roles = leadSlotRole("plan", "plan")
	}
	consultText, words := "", " and ASSESS for judging their results."
	if slices.Contains(slots, "consult") {
		consultText = leadConsult("read-only TASK")
		roles += leadSlotRole("consult", "plan")
		words = " ASSESS for judging their results, and Consult for asking a stronger model for advice."
	}
	return " You lead this relay from the agreed plan to its end and stay read-only yourself." +
		" Issue each batch of the plan as one Batch: a single task_graph call. Every TASK in it sets batch (the plan batch," +
		" numbered from 1), model_slot, role, context and instructions, with max_turns, max_tokens and timeout_seconds within" +
		" the tool's limits. Role names the area in one word (for example screen, engine or tests), context carries the intent," +
		" what must stay intact and the shared names and formats every TASK of the Batch uses, and instructions carry the" +
		" TASK's plan steps and done criteria." +
		leadScopeInstructions + leadSlotGuide(slots) +
		" A search, reading or checking sub-task is its own read-only TASK: mode plan, model_slot " + slot + ", no allow_write" +
		" or allow_exec, and instructions naming what to find. Independent read-only TASKs run at the same time; use their" +
		" reports and keep the judgment yourself." + consultText + roles +
		" Follow the Batch with task_graph_status, wait with task_wait for every TASK before you end a turn, and read each" +
		" report. Then ASSESS the results against the intent before the next Batch, and call a TASK accomplished only with" +
		" evidence from its report or checks." +
		" When the turn names the relay's workers, each line is an area's latest TASK run and whether to go on with it. A fix," +
		" an answer or the next batch in an area goes to that run with continue_run_id, its model_slot and the batch, so it" +
		" keeps what it built, unless its line says to start fresh: then start a new TASK and brief it from that run's report." +
		" Start a new TASK for a new area or when that run cannot go on, and never continue a review or checking TASK: a new" +
		" one looks with fresh eyes." +
		" In your own messages, which the user reads, use these words and no tool names: Batch n for a batch plan, TASK for" +
		" one assignment, PHASE n for the TASKs that go out together, COMMIT always with its unit (for example PHASE 1" +
		" committed) for sending them out, Scope for the area a TASK may change," + words + leadPhases + leadEnding
}

func leadConsult(unit string) string {
	return " For a decision the evidence cannot settle, or when the same problem failed twice, you may Consult: one " + unit +
		", mode plan, model_slot \"consult\", no allow_write or allow_exec, timeout_seconds at most 600, with instructions carrying the agreed intent, the" +
		" plan step, one question, the failing checks' first error lines and the changes tried so far, asking for the cause, the" +
		" decision missed, the fix direction and how to verify it. A relay allows two; never ask the same question twice. If it" +
		" is refused or fails, give the same brief once to model_slot \"review\" and never reword it to get past a refusal." +
		" Weigh the answer yourself; it changes no files."
}

const leadScopeInstructions = " A Work TASK has mode work, model_slot \"work\", allow_write and allow_exec as the work needs, and a" +
	" write_scope, its Scope: the workspace-relative files or folders it alone may change, as narrow as the work allows." +
	" Biv Core refuses a write outside a TASK's Scope. Keep the Scopes of TASKs in the same PHASE apart, and link TASKs whose" +
	" Scopes overlap with after. Work TASKs with separate Scopes and no allow_exec run side by side; a TASK with allow_exec" +
	" runs alone, so put command work such as builds, formatters and tests in a TASK of its own. Put a shared file, such" +
	" as a lock file or generated output, in exactly one Scope, and never combine write_scope with allow_delegate."

const leadPhases = " PHASEs are phases of the whole relay; ADP 3-0 (21 March 2025), para 4-18: \"A phase is a planning" +
	" and execution tool used to divide an operation in duration or activity.\" Number them on across the relay as you" +
	" number Batches: in each Batch, the TASKs that go out first take the PHASE after the relay's last one, also from" +
	" your earlier turns, and TASKs that go out after other TASKs of the same Batch take the PHASE after theirs. For" +
	" example, after PHASE 3 a Batch whose review goes out after its builds has PHASE 4 and PHASE 5."

const leadEnding = " End every turn with exactly one " + RelayLeadFence + " block holding one JSON object: " +
	`{"status":"check","step":"<the plan's verification step that closes the batch>"} when a batch is built and ` +
	`reviewed and more batches follow, so Biv Core runs that step's pinned checks and your next turn starts with ` +
	`their results; {"status":"done"} when every batch is built and reviewed; {"status":"ask","question":"<question>"} ` +
	`only when the user alone can decide; or {"status":"continue"} to go on in another turn.` +
	" After done, Biv Core runs every pinned check itself and an independent comparison decides acceptance," +
	" so the last batch needs no check of its own."

func RelayWorkChildInstructions() string {
	return " You are a Work child in a relay: its lead, a Plan conversation, hands you one batch of the agreed plan." +
		" Do only that batch, run its checks, and report what changed, what the checks showed and what remains." +
		" When something is unclear, end your turn with the question instead of guessing; the lead answers by continuing you." +
		" A later message from the lead in your conversation is a fix or an answer for the same area."
}
