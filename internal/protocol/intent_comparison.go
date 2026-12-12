package protocol

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

const IntentComparisonFence = "```biv-comparison"
const IntentComparisonHeader = "Biv task: closing intent comparison v1.\n"

type IntentEvidenceRef struct {
	RunID    string `json:"run_id"`
	Sequence uint64 `json:"sequence"`
}

type IntentVerdict struct {
	ID       string              `json:"id"`
	Verdict  string              `json:"verdict"`
	Reason   string              `json:"reason"`
	Evidence []IntentEvidenceRef `json:"evidence"`
}

type IntentComparison struct {
	Version         int               `json:"version"`
	Intent          IntentReference   `json:"intent"`
	Subject         IntentEvidenceRef `json:"subject"`
	Criteria        []IntentVerdict   `json:"criteria"`
	Quality         []IntentVerdict   `json:"quality,omitempty"`
	ReviewReference *ReviewReference  `json:"review_reference,omitempty"`
}

type IntentComparisonReceipt struct {
	Run        Run              `json:"run"`
	Source     Event            `json:"source"`
	Subject    Run              `json:"subject"`
	Intent     IntentRecord     `json:"intent"`
	Comparison IntentComparison `json:"comparison"`
	Evidence   []Event          `json:"evidence"`
	AllMet     bool             `json:"all_met"`
}

func ParseIntentComparison(text string, carried ...IntentEvidenceRef) (IntentComparison, error) {
	lines := strings.Split(text, "\n")
	start, block, found := -1, "", false
	for index, line := range lines {
		line = strings.TrimSpace(line)
		if line == IntentComparisonFence {
			if start >= 0 || found {
				return IntentComparison{}, fmt.Errorf("%w: exactly one intent comparison block required", ErrInvalid)
			}
			start = index + 1
		} else if start >= 0 && line == "```" {
			block, start, found = strings.Join(lines[start:index], "\n"), -1, true
		}
	}
	if !found || start >= 0 || len(block) > 64<<10 || !utf8.ValidString(block) {
		return IntentComparison{}, fmt.Errorf("%w: complete intent comparison block below 64 KiB required", ErrInvalid)
	}
	var comparison IntentComparison
	if err := DecodeGoalJSON([]byte(block), &comparison); err != nil {
		return comparison, fmt.Errorf("%w: intent comparison: %v", ErrInvalid, err)
	}
	if comparison.Version != 1 || comparison.Intent.Validate() != nil ||
		ValidateID(comparison.Subject.RunID) != nil || comparison.Subject.Sequence == 0 ||
		len(comparison.Criteria) < 1 || len(comparison.Criteria) > 64 {
		return comparison, fmt.Errorf("%w: invalid comparison identity or criterion count", ErrInvalid)
	}
	if ref := comparison.ReviewReference; ref != nil {
		if ref.Validate() != nil || ref.RunID != comparison.Subject.RunID || ref.Sequence > comparison.Subject.Sequence {
			return comparison, fmt.Errorf("%w: review must belong to the comparison subject prefix", ErrInvalid)
		}
	}
	seen := make(map[string]bool)
	if len(comparison.Quality) != 0 && len(comparison.Quality) != 3 {
		return comparison, fmt.Errorf("%w: quality review requires checks, scope and coverage", ErrInvalid)
	}
	for _, quality := range comparison.Quality {
		if quality.ID != "quality-checks" && quality.ID != "quality-scope" && quality.ID != "quality-coverage" {
			return comparison, fmt.Errorf("%w: unsupported quality dimension", ErrInvalid)
		}
	}
	for _, criterion := range slices.Concat(comparison.Criteria, comparison.Quality) {
		if ValidateID(criterion.ID) != nil || seen[criterion.ID] || !intentText(criterion.Reason, 4096) ||
			len(criterion.Evidence) > 16 ||
			criterion.Verdict != "met" && criterion.Verdict != "not_met" && criterion.Verdict != "not_verifiable" ||
			criterion.Verdict == "met" && len(criterion.Evidence) == 0 {
			return comparison, fmt.Errorf("%w: invalid, duplicate or unsupported criterion verdict", ErrInvalid)
		}
		seen[criterion.ID] = true
		refs := make(map[IntentEvidenceRef]bool)
		for _, ref := range criterion.Evidence {
			inPrefix := ref.RunID == comparison.Subject.RunID && ref.Sequence != 0 && ref.Sequence <= comparison.Subject.Sequence
			if !inPrefix && !slices.Contains(carried, ref) || refs[ref] {
				return comparison, fmt.Errorf("%w: comparison evidence must reference its subject prefix or a check its review carried, once", ErrInvalid)
			}
			refs[ref] = true
		}
	}
	return comparison, nil
}

func IntentComparisonInstructions() string {
	return IntentComparisonHeader + userReportInstructions +
		"You are Biv's closing Plan. Compare the completed work with the exact pinned original intent and its recorded completion criteria. " +
		"Use the language of the original user's request for the user-facing report, not the language of the surrounding review metadata. " +
		"Do not conduct a new intake interview, invent criteria, enlarge scope, create a new plan, modify files or run commands. " +
		"Use the supplied subject event index and actual conversation/tool evidence. A passed tool call does not by itself prove a criterion: explain why the evidence demonstrates the requested behavior. " +
		"Record not_met for a demonstrated shortfall and not_verifiable for missing, failed, partial or ambiguous evidence. " +
		"Judge evidence against each original promise, not against the mere presence of a passing command, a successful read or an author's completion claim. " +
		"If an agreed test does not exercise a promise and no other observation proves it, mark that criterion not_verifiable even when every command returned success. " +
		"If an actual observation contradicts a promise, mark it not_met even when the tests passed. " +
		"Weak agreed tests are not by themselves a reason to fail a promise already proved by independent observations; record the test weakness in quality-checks and explain the separate proof. " +
		"Check that quality-coverage and every met criterion agree about what was actually observed. A missing observation cannot be hidden only in a quality-checks warning. " +
		"When proving a promise needs unavailable authority, external sending, payment or deployment, state the missing observation and required decision, and mark the criterion not_verifiable. Never treat a local mock as proof of a real external effect. " +
		"When that missing observation cannot be obtained within the current scope and authority, put one " + RelayFence +
		` block before the comparison block: {"version":1,"action":"hold","reason":"The missing observation and the user's decision needed to obtain it."}. ` +
		"This asks the workflow to hold instead of spending repairs on unavailable authority. Do not add it for a fix or observation available within the existing task, or for weak tests alone when all promises are independently proved. " +
		"excerpt_truncated describes only the index excerpt, not the underlying command's output_state. Before treating a shortened excerpt as missing evidence, use read_run_event with its sequence and a narrow field to inspect the complete original. Keep the original source references in your verdict. " +
		"The review view contains target metadata and change records without duplicate stored file bodies. Complete added-file changes may carry content_ref instead of their full-file diff; retrieve the exact original once with read_run_event using sequence, field review_file and path when needed. " +
		"Modified, deleted, partial or unavailable-source diffs remain inline. Reuse complete evidence already present in this comparison context instead of fetching the same immutable bytes again. Never substitute a newer live file. " +
		"Keep proposals for later work separate. The report is an assessment, not owner approval or acceptance. " +
		"Append exactly one " + IntentComparisonFence + " JSON block with version 1, the supplied intent reference, subject {run_id,sequence}, " +
		"and criteria [{id,verdict,reason,evidence:[{run_id,sequence}]}]. Cover every recorded criterion exactly once. " +
		"Allowed verdicts are met, not_met, not_verifiable. Each met verdict needs at least one successful subject-prefix observation. " +
		"Independently review quality even when the recorded commands passed. Inspect whether checks assert behavior and would catch the original defect, " +
		"whether the reviewed changes stay in scope without weakening existing checks, and whether boundary cases or requested surfaces were missed. " +
		"Use a SEPARATE top-level quality array, not entries in criteria: quality:[{id,verdict,reason,evidence:[{run_id,sequence}]}]. " +
		"The criteria array contains only the original criterion IDs. The quality array contains exactly quality-checks, quality-scope and quality-coverage once each. " +
		"Choose evidence from the supplied observation index; complete reviewed snapshots and successful command receipts are observations, not acceptance. " +
		"Use final_report to assess requested reporting and attribution, and prior_sources when provided to inspect already retrieved immutable originals. " +
		"An authored report proves only what was reported, never that its action claims occurred; cite successful observations alongside it for a met verdict. " +
		"A complete nonzero command result may document reproduction only when the same verdict also cites a later successful identical argv/cwd invocation bound to the reviewed target. The failed result remains a failure, not a passing final check. " +
		"These are assessments of the existing task, not extra feature requirements. Give concrete defects or evidence limitations, not generic demands for more tests. " +
		"Never use an assistant claim alone, a run state or an unexecuted command as proof. Use only event references in the supplied subject prefix."
}

func IsIntentComparisonRun(run Run) bool {
	data, err := json.Marshal(run)
	if err != nil {
		return false
	}
	var body struct {
		Request Request `json:"request"`
	}
	if json.Unmarshal(data, &body) != nil {
		return false
	}
	return body.Request.Mode == "plan" && ValidateID(body.Request.SourceRunID) == nil &&
		body.Request.SourceSequence > 0 && strings.HasPrefix(body.Request.Instructions, IntentComparisonHeader)
}
