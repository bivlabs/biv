package client

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bivlabs/biv/internal/protocol"
)

const (
	goalBatchesField = "engine_batches"
	goalBatchBudget  = 8 << 10
	goalBatchReads   = 48
	goalBatchReport  = 512
	goalBatchReserve = 256
)

const goalBatchesSource = "Biv Core's graph and run records of the relay's Batches, read by the goal policy: engine-recorded facts, not any agent's claim"

const goalBatchesInstruction = " " + goalBatchesField + " holds Biv Core's own records of the relay's Batches, not any agent's claim: " +
	"it is the evidence for criteria about how the work was split or run, so judge those criteria from it and cite the subject observations they concern."

type goalBatchTask struct {
	ID         string    `json:"id"`
	Mode       string    `json:"mode"`
	ModelSlot  string    `json:"model_slot,omitempty"`
	Role       string    `json:"role,omitempty"`
	Scope      []string  `json:"scope,omitempty"`
	After      []string  `json:"after,omitempty"`
	State      string    `json:"state"`
	RunID      string    `json:"run_id"`
	Started    string    `json:"started_at,omitempty"`
	Ended      string    `json:"ended_at,omitempty"`
	Overlapped *[]string `json:"overlapped_build_tasks,omitempty"`
	Report     string    `json:"report,omitempty"`
	batch      int
	start, end time.Time
	report     string
}

type goalBatch struct {
	Number int             `json:"batch"`
	Lead   string          `json:"lead_run_id"`
	ID     string          `json:"graph_id"`
	State  string          `json:"state"`
	Tasks  []goalBatchTask `json:"tasks"`
}

type goalBatchBlock struct {
	Source  string      `json:"source"`
	Batches []goalBatch `json:"batches"`
	Omitted string      `json:"omitted,omitempty"`
}

func goalLeadRan(cp *protocol.GoalCheckpoint, receipt json.RawMessage) {
	var run struct {
		RunID string `json:"run_id"`
	}
	if json.Unmarshal(receipt, &run) == nil && run.RunID != "" && !slices.Contains(cp.LeadRuns, run.RunID) {
		cp.LeadRuns = append(cp.LeadRuns, run.RunID)
	}
}

func (c *Client) goalBatches(ctx context.Context, cp protocol.GoalCheckpoint) (batches []goalBatch, short string, err error) {
	if !cp.Lead {
		return nil, "", nil
	}
	reads, unreadLeads, untimed := 0, 0, 0
	read := func() bool {
		if reads >= goalBatchReads {
			return false
		}
		reads++
		return true
	}
	for _, lead := range cp.LeadRuns {
		if !read() {
			unreadLeads++
			continue
		}
		graphs, err := c.Graphs(ctx, lead)
		if err != nil {
			return nil, "", err
		}
		if len(graphs) == 0 {
			continue
		}
		reports := map[string]string{}
		if read() {
			if _, err := c.Events(ctx, lead, 0, func(event protocol.Event) error {
				if event.Kind != "task_result" {
					return nil
				}
				var body struct {
					TaskResult *struct {
						Run struct {
							ID string `json:"id"`
						} `json:"run"`
						Output string `json:"output"`
					} `json:"task_result"`
				}
				if json.Unmarshal(goalRaw(event), &body) == nil && body.TaskResult != nil {
					reports[body.TaskResult.Run.ID] = body.TaskResult.Output
				}
				return nil
			}); err != nil {
				return nil, "", err
			}
		}
		for _, graph := range graphs {
			batch := goalBatch{Number: len(batches) + 1, Lead: lead, ID: graph.ID, State: graph.State}
			for i, node := range graph.Nodes {
				mode := graph.Request.Nodes[i].Task.Mode
				if mode == "" {
					mode = "plan"
				}
				task := goalBatchTask{ID: node.ID, Mode: mode, ModelSlot: node.ModelSlot, Role: node.Role,
					Scope: node.WriteScope, After: node.After, State: node.State, RunID: node.RunID, report: reports[node.RunID], batch: node.Batch}
				if !read() {
					untimed++
					batch.Tasks = append(batch.Tasks, task)
					continue
				}
				run, err := c.Snapshot(ctx, node.RunID)
				if err != nil {
					return nil, "", err
				}
				var times struct {
					State     protocol.State `json:"state"`
					CreatedAt time.Time      `json:"created_at"`
					UpdatedAt time.Time      `json:"updated_at"`
				}
				if err := json.Unmarshal(goalRaw(run), &times); err != nil {
					return nil, "", err
				}
				task.start = times.CreatedAt
				switch times.State {
				case protocol.Completed, protocol.Failed, protocol.Cancelled, protocol.Interrupted:
					task.end = times.UpdatedAt
				}
				batch.Tasks = append(batch.Tasks, task)
			}
			batches = append(batches, batch)
		}
	}
	goalBatchOverlaps(batches)
	if unreadLeads > 0 || untimed > 0 {
		short = fmt.Sprintf("core reads stopped at %d: %d lead turns unread, run times missing for %d TASKs", goalBatchReads, unreadLeads, untimed)
	}
	return batches, short, nil
}

func goalBatchOverlaps(batches []goalBatch) {
	end := func(t goalBatchTask) time.Time {
		if t.end.IsZero() {
			return time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
		}
		return t.end
	}
	for i := range batches {
		for j := range batches[i].Tasks {
			a := &batches[i].Tasks[j]
			if a.Mode != "work" || a.start.IsZero() {
				continue
			}
			with := []string{}
			for k := range batches {
				for l, b := range batches[k].Tasks {
					if (k != i || l != j) && b.Mode == "work" && !b.start.IsZero() &&
						a.start.Before(end(b)) && b.start.Before(end(*a)) {
						with = append(with, fmt.Sprintf("%d/%s", batches[k].Number, b.ID))
					}
				}
			}
			a.Overlapped = &with
		}
	}
}

func goalBatchesBlock(batches []goalBatch, short string, budget int) json.RawMessage {
	stamp := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.UTC().Format("2006-01-02T15:04:05.000Z07:00")
	}
	block := goalBatchBlock{Source: goalBatchesSource, Batches: []goalBatch{}}
	fits := func() bool { return len(goalRaw(block)) <= budget-goalBatchReserve }
	total, left, full := 0, 0, false
	for _, batch := range batches {
		total += len(batch.Tasks)
		if full {
			left += len(batch.Tasks)
			continue
		}
		tasks := batch.Tasks
		batch.Tasks = []goalBatchTask{}
		block.Batches = append(block.Batches, batch)
		if !fits() {
			block.Batches, full = block.Batches[:len(block.Batches)-1], true
			left += len(tasks)
			continue
		}
		last := &block.Batches[len(block.Batches)-1]
		for _, task := range tasks {
			if full {
				left++
				continue
			}
			task.Started, task.Ended = stamp(task.start), stamp(task.end)
			last.Tasks = append(last.Tasks, task)
			if !fits() {
				last.Tasks, full = last.Tasks[:len(last.Tasks)-1], true
				left++
			}
		}
	}
	reportsLeft := 0
	for i := range block.Batches {
		for j := range block.Batches[i].Tasks {
			task := &block.Batches[i].Tasks[j]
			if task.report == "" {
				continue
			}
			task.Report = task.report
			if len(task.Report) > goalBatchReport {
				task.Report = strings.ToValidUTF8(task.Report[:goalBatchReport], "") + " [truncated]"
			}
			if !fits() {
				task.Report = ""
				reportsLeft++
			}
		}
	}
	var notes []string
	if left > 0 || reportsLeft > 0 {
		notes = append(notes, fmt.Sprintf("beyond %d bytes: the last %d of %d TASKs; the final reports of %d listed TASKs", budget, left, total, reportsLeft))
	}
	if short != "" {
		notes = append(notes, short)
	}
	block.Omitted = strings.Join(notes, "; ")
	return goalRaw(block)
}
