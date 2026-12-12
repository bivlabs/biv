package runtools_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/runtools"
	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/desktop"
	"github.com/bivlabs/biv/core/internal/ext/extport"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/statefixture"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/protocol"
)

type limitedBackend struct {
	provider.Backend
	probe bool
}

func (b limitedBackend) Complete(_ context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
	if b.probe && in.Messages[len(in.Messages)-1].Role == provider.User {
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "probe", Name: "browser_act", Arguments: []byte(`{"action":"click","ref":"s1e3"}`)}}}, nil
	}
	return provider.Turn{}, &provider.HTTPError{Status: 429, Code: "usage_limit_reached"}
}

type fixtureCredentials struct{}

func (fixtureCredentials) Get(_ context.Context, _ provider.Name, mode provider.AuthMode) (provider.Credential, error) {
	return provider.Credential{Mode: mode, AccessToken: "fixture"}, nil
}

type noHelper struct{ desktop.Helper }

type emptyCatalog struct {
	extport.Tools
	extport.Manager
}

func (emptyCatalog) Offer(context.Context, extport.Scope, string) ([]extport.Tool, string, error) {
	return nil, strings.Repeat("0", 64), nil
}

type offerCase struct {
	mode                         string
	attendance                   protocol.Attendance
	loop, dev, unattended, probe bool
}

func limitRun(t *testing.T, tc offerCase) (core.Run, []string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	dir := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	e, err := core.New(ctx, core.Config{Directory: dir, State: statefixture.Stores(t, dir), Credentials: fixtureCredentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: limitedBackend{probe: tc.probe}}, Helper: noHelper{}, ExtTools: emptyCatalog{},
		SetLanguage: func(context.Context, string) error { return errors.New("unexpected change") }})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	}()
	modes := []string{"fresh"}
	if tc.dev {
		modes = append(modes, "dev")
	}
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	q := core.Request{RequestID: "test", Prompt: "fixture", Mode: tc.mode, Workspace: workspace,
		Provider: provider.OpenAI, Auth: provider.OAuth, Model: "fixture", Unattended: tc.unattended,
		AllowWrite: tc.mode == "work", AllowExec: tc.mode == "work", MaxTurns: 2, MaxRetries: 2,
		Browser: &browser.Policy{Caller: "test", Modes: modes, MaxReads: 2, Priority: "background"}}
	if tc.loop {
		q.Loop.Version = 1
	}
	if tc.attendance != "" {
		q.ClientID = "task"
		ctx = core.WithMutation(ctx, core.MutationRecord{Key: "test", Digest: "test", Reservation: &core.ReservationOrigin{
			Key: "reservation", Digest: "reservation", Session: core.SessionID(string(tc.attendance) + "-test"), CreatedAt: time.Now().UTC(),
		}}, func(_ context.Context, commit func() error) error { return commit() })
	}
	q, err = core.ParseRequest(q)
	if err != nil {
		t.Fatal(err)
	}
	run, err := e.Submit(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	var cursor uint64
	var refused bool
	for {
		final, events, changed, err := e.EventBatch(run.ID, cursor)
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range events {
			cursor = ev.Sequence
			if ev.Prefix != nil {
				for _, d := range ev.Prefix.Tools {
					names = append(names, d.Name)
				}
			}
			if ev.Message != nil && ev.Message.ToolCallID == "probe" {
				var result struct{ Refused string }
				refused = ev.Message.IsError && json.Unmarshal([]byte(ev.Message.Content), &result) == nil && result.Refused == "not_available"
			}
			if ev.Kind == "tool_started" && !tc.probe || ev.Approval != nil || ev.Question != nil {
				t.Fatalf("unexpected event %s", ev.Kind)
			}
		}
		if cursor < final.Sequence {
			continue
		}
		if final.State != core.Running {
			if final.Attendance != tc.attendance || final.Request.Unattended != tc.unattended || len(names) == 0 || refused != tc.probe {
				t.Fatalf("attendance=%q unattended=%t tools=%d refused=%t failure=%+v", final.Attendance, final.Request.Unattended, len(names), refused, final.Failure)
			}
			return final, names
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-changed:
		}
	}
}

func TestPersonalToolOffer(t *testing.T) {
	for _, tc := range []struct {
		name       string
		attendance protocol.Attendance
		unattended bool
		dev        bool
		personal   bool
	}{
		{"attended", "", false, false, true},
		{"unattended", "", true, false, false},
		{"declared", protocol.Attended, false, false, false},
		{"declared-with-dev", protocol.Attended, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, names := limitRun(t, offerCase{mode: "work", loop: true, dev: tc.dev, attendance: tc.attendance, unattended: tc.unattended, probe: !tc.personal})
			for _, name := range []string{"computer_apps", "computer_act", "computer_observe", "browser_handoff", "browser_signins", "show_in_browser"} {
				if slices.Contains(names, name) != tc.personal {
					t.Fatalf("personal tool %s, offer %v", name, names)
				}
			}
			if slices.Contains(names, "browser_act") != (tc.personal || tc.dev) || !slices.Contains(names, "read_page") {
				t.Fatalf("browser offer %v", names)
			}
		})
	}
}

func TestNoPlanPurchaseToolAndLimitHandsOff(t *testing.T) {
	reviewed := strings.Fields(`read_file look_at_video list_files find_files search route_map write_file append_file edit_file file_batch run_command resolve_command
		process_start process_read process_wait process_input process_cancel task_list task_status task_send task_spawn task_team
		task_graph task_graph_status task_graph_cancel task_wait task_cancel memory_search memory_get memory_source memory_update
		read_input conversation_search conversation_read read_run_event read_command_output read_evidence_file read_evidence_manifest
		skill_read skill_select ask_user read_source search_web read_page observe_html browser_open browser_snapshot browser_find
		browser_text browser_screenshot browser_wait browser_act browser_console browser_baseline browser_layout browser_contrast
		browser_motion browser_style show_in_browser browser_handoff browser_signins lsp_query rename_symbol set_brief set_todo list_changes name_save_point undo_changes keep_on_branch combine_work pick_trial
		computer_apps computer_act computer_observe language_set name_conversation choose_model show_plan_page set_reminder list_reminders change_reminder
		preview_approvals
		add_service add_plugin list_extensions`)
	check := func(name string) {
		t.Helper()
		if !slices.Contains(reviewed, name) {
			t.Fatalf("unreviewed native capability %q", name)
		}
	}
	for _, s := range tools.WorkspaceSpecs(func(e tools.Executor) tools.Executor { return e }) {
		check(s.Name)
	}
	for _, s := range runtools.Specs(func(v runtools.View) runtools.View { return v }) {
		check(s.Name)
	}
	for _, mode := range []string{"work", "plan"} {
		for _, unattended := range []bool{false, true} {
			r, names := limitRun(t, offerCase{mode: mode, loop: mode == "work", dev: true, unattended: unattended})
			for _, name := range names {
				check(name)
			}
			f := r.Failure
			if r.State != core.Failed || f == nil || f.Action != "stop" || f.FailureReason != "plan_window_used" ||
				f.FailureAction != "stop_owner" || f.Outcome != "stopped" || f.Attempt != 1 || f.Effects != (core.RunEffects{}) {
				t.Fatalf("%s unattended=%t failure=%+v", mode, unattended, f)
			}
		}
	}
}
