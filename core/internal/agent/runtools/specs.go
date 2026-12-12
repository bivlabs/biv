package runtools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	"github.com/bivlabs/biv/core/protocol"
)

type Handler func(context.Context, provider.ToolCall) (string, error)

type Family struct {
	Definitions []provider.Tool
	Run         Handler
}

func (f Family) operation(name string, conditional bool) (registry.Operation, bool) {
	var def provider.Tool
	for _, candidate := range f.Definitions {
		if candidate.Name == name {
			def = candidate
			break
		}
	}
	offered := def.Name != ""
	def.Parameters = bytes.Clone(def.Parameters)
	validate := func(call provider.ToolCall) error {
		if call.Name != name {
			return tools.ErrArguments
		}
		return nil
	}
	var grant func() error
	if conditional || !offered {
		grant = func() error {
			if !offered {
				return fmt.Errorf("%w: unknown tool %q", tools.ErrArguments, name)
			}
			return nil
		}
	}
	op := registry.Operation{Tool: def, Validate: validate, RequireGrant: grant}
	if offered && (name == "undo_changes" || name == "keep_on_branch" || name == "combine_work" || name == "pick_trial") {
		op.WorkspaceClaim, op.Grant = true, registry.WriteGrant
	}
	if offered && f.Run == nil {
		return op, true
	}
	op.Run = func(ctx context.Context, call provider.ToolCall) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if err := validate(call); err != nil {
			return "", err
		}
		if grant != nil {
			if err := grant(); err != nil {
				return "", err
			}
		}
		return f.Run(ctx, call)
	}
	return op, offered
}

type View struct {
	TaskDefinitions                                                                                                        []provider.Tool
	TaskList, TaskStatus, TaskSend, TaskSpawn, TaskTeam, TaskGraph, TaskGraphStatus, TaskGraphCancel, TaskWait, TaskCancel Handler
	Memory                                                                                                                 Family
	Input, Conversation, SourceEvent, CommandOutput                                                                        Family
	EvidenceFile, EvidenceManifest                                                                                         Family
	Skill, Selection, Question                                                                                             Family
	Research, Browse, HTML, Page, LSP                                                                                      Family
	Loop                                                                                                                   Family
	Changes                                                                                                                Family

	AllowsMode func(string) bool
	Assess     func(context.Context, provider.ToolCall) tools.Assessment
}

func Specs[I any](view func(I) View) []registry.Spec[I, tools.Assessment] {
	var specs []registry.Spec[I, tools.Assessment]
	type entry struct {
		name    string
		effects registry.Effects
		resolve func(View, target) registry.Effects
	}
	family := func(id string, conditional bool, selectFamily func(View) Family, entries ...entry) {
		for _, d := range entries {
			specs = append(specs, registry.Spec[I, tools.Assessment]{
				Name: d.name, Source: registry.Source{Kind: registry.Builtin, ID: id}, Item: protocol.ItemTool,
				Effects: d.effects, Opaque: d.effects == 0 || d.resolve != nil,
				Assess: func(ctx context.Context, in I, call provider.ToolCall) registry.Assessment[tools.Assessment] {
					v := view(in)
					a := registry.Assessment[tools.Assessment]{Facts: v.Assess(ctx, call)}
					if call.Name == d.name && d.resolve != nil {
						var args target
						if json.Unmarshal(call.Arguments, &args) == nil {
							a.Effects = d.resolve(v, args)
						}
					}
					return a
				},
				Factory: func(in I) (registry.Operation, bool) {
					return selectFamily(view(in)).operation(d.name, conditional)
				},
			})
		}
	}
	task := func(name string, effects registry.Effects, handler func(View) Handler) {
		family("task", true, func(v View) Family { return Family{Definitions: v.TaskDefinitions, Run: handler(v)} }, entry{name, effects, nil})
	}
	task("task_list", registry.Read, func(v View) Handler { return v.TaskList })
	task("task_status", registry.Read, func(v View) Handler { return v.TaskStatus })
	task("task_send", registry.Write, func(v View) Handler { return v.TaskSend })
	task("task_spawn", registry.Write, func(v View) Handler { return v.TaskSpawn })
	task("task_team", registry.Write, func(v View) Handler { return v.TaskTeam })
	task("task_graph", registry.Write, func(v View) Handler { return v.TaskGraph })
	task("task_graph_status", registry.Read, func(v View) Handler { return v.TaskGraphStatus })
	task("task_graph_cancel", registry.Write, func(v View) Handler { return v.TaskGraphCancel })
	task("task_wait", registry.Read, func(v View) Handler { return v.TaskWait })
	task("task_cancel", registry.Write, func(v View) Handler { return v.TaskCancel })
	family("memory", true, func(v View) Family { return v.Memory },
		entry{"memory_search", registry.Read, nil},
		entry{"memory_get", registry.Read, nil},
		entry{"memory_source", registry.Read, nil},
		entry{"memory_update", registry.Write, nil},
	)
	family("input", true, func(v View) Family { return v.Input },
		entry{"read_input", registry.Read, nil},
	)
	family("conversation", true, func(v View) Family { return v.Conversation },
		entry{"conversation_search", registry.Read, nil},
		entry{"conversation_read", registry.Read, nil},
	)
	family("evidence", true, func(v View) Family { return v.SourceEvent },
		entry{"read_run_event", registry.Read, nil},
	)
	family("evidence", false, func(v View) Family { return v.CommandOutput },
		entry{"read_command_output", registry.Read, nil},
	)
	family("evidence", true, func(v View) Family { return v.EvidenceFile },
		entry{"read_evidence_file", registry.Read, nil},
	)
	family("evidence", true, func(v View) Family { return v.EvidenceManifest },
		entry{"read_evidence_manifest", registry.Read, nil},
	)
	family("skill", true, func(v View) Family { return v.Skill },
		entry{"skill_read", registry.Read, nil},
	)
	family("skill", true, func(v View) Family { return v.Selection },
		entry{"skill_select", registry.Write, nil},
	)
	family("question", false, func(v View) Family { return v.Question },
		entry{"ask_user", registry.Write, nil},
	)
	family("research", true, func(v View) Family { return v.Research },
		entry{"read_source", registry.Outbound, sourceTarget},
	)
	family("browser", true, func(v View) Family { return v.Browse },
		entry{"search_web", registry.Outbound, searchTarget},
		entry{"read_page", registry.Outbound, pageTarget},
	)
	family("browser", true, func(v View) Family { return v.HTML },
		entry{"observe_html", registry.Read, htmlTarget},
	)
	family("browser", true, func(v View) Family { return v.Page },
		entry{"browser_open", registry.Read | registry.Outbound, openTarget},
		entry{"browser_snapshot", 0, nil},
		entry{"browser_find", 0, nil},
		entry{"browser_text", 0, nil},
		entry{"browser_screenshot", 0, nil},
		entry{"browser_wait", 0, nil},
		entry{"browser_act", 0, nil},
		entry{"browser_console", 0, nil},
		entry{"browser_baseline", 0, nil},
		entry{"browser_layout", 0, nil},
		entry{"browser_contrast", 0, nil},
		entry{"browser_motion", 0, nil}, entry{"browser_style", 0, nil},
		entry{"show_in_browser", registry.Outbound, nil},
		entry{"browser_handoff", registry.Outbound, nil},
		entry{"browser_signins", registry.Outbound, nil},
	)
	family("lsp", true, func(v View) Family { return v.LSP },
		entry{"lsp_query", registry.Read, nil},
		entry{"rename_symbol", registry.Write, nil},
	)
	family("loop", true, func(v View) Family { return v.Loop },
		entry{"set_brief", registry.Write, nil},
		entry{"set_todo", registry.Write, nil},
	)
	family("loop", true, func(v View) Family { return v.Changes },
		entry{"list_changes", registry.Read, nil},
		entry{"name_save_point", registry.Read, nil},
		entry{"undo_changes", registry.Write, nil},
		entry{"keep_on_branch", registry.Write, nil},
		entry{"combine_work", registry.Write, nil},
		entry{"pick_trial", registry.Write, nil},
	)
	return specs
}
