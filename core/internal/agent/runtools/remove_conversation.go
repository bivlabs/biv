package runtools

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	p "github.com/bivlabs/biv/core/protocol"
)

const (
	RemoveFind      = "find"
	RemoveRemove    = "remove"
	RemoveRestore   = "restore"
	RemoveDeleteNow = "delete_now"
	RemoveOnLeave   = "remove_on_leave"
	KeepOnLeave     = "keep_on_leave"
)

const (
	RemoveNotFound    = "not_found"
	RemoveNotOffered  = "not_offered"
	RemoveInUse       = "in_use"
	RemoveRunning     = "running"
	RemoveRead        = "read_by_another"
	RemoveExpired     = "expired"
	RemoveNotAttended = "not_attended"
)

type RemoveConversationArgs struct {
	Action       string `json:"action"`
	Words        string `json:"words,omitempty"`
	Conversation string `json:"conversation,omitempty"`
}

type ConversationCandidate struct {
	ID      string     `json:"id"`
	Title   string     `json:"title"`
	Created time.Time  `json:"created"`
	Turns   int        `json:"turns"`
	Until   *time.Time `json:"removed_until,omitempty"`
}

type RemoveConversationResult struct {
	Action       string                  `json:"action"`
	Done         bool                    `json:"done"`
	Conversation *ConversationCandidate  `json:"conversation,omitempty"`
	Candidates   []ConversationCandidate `json:"candidates,omitempty"`
	Refused      string                  `json:"refused,omitempty"`
	Until        *time.Time              `json:"until,omitempty"`
	NotesAside   int                     `json:"notes_set_aside,omitempty"`
	NotesBack    int                     `json:"notes_back,omitempty"`
	NotesDeleted int                     `json:"notes_deleted,omitempty"`
	Said         string                  `json:"said,omitempty"`
}

type ConversationRemoval struct {
	Run   func(ctx context.Context, callID string, args RemoveConversationArgs) (RemoveConversationResult, error)
	Title func(conversation string) string
}

const removeConversationSchema = `{"type":"object","properties":{"action":{"type":"string","enum":["find","remove","restore","delete_now","remove_on_leave","keep_on_leave"]},` +
	`"words":{"type":"string","minLength":1,"maxLength":200},"conversation":{"type":"string","minLength":1,"maxLength":200}},` +
	`"required":["action"],"oneOf":[` +
	`{"properties":{"action":{"enum":["find","remove","restore","delete_now"]}},"required":["words"],"not":{"required":["conversation"]}},` +
	`{"properties":{"action":{"enum":["find","remove","restore","delete_now"]}},"required":["conversation"],"not":{"required":["words"]}},` +
	`{"properties":{"action":{"enum":["remove_on_leave","keep_on_leave"]}},"not":{"anyOf":[{"required":["words"]},{"required":["conversation"]}]}}],"additionalProperties":false}`

const removeConversationDescription = "Use only when the person asks to remove, bring back or delete for good one of their saved conversations; never on your own. " +
	"Pass their words, or a conversation id this tool offered earlier in this turn. remove takes it out of the list for 7 days; restore brings it back within them; " +
	"delete_now deletes it at once and asks the person first, and acts only on an offered conversation id. " +
	"When the words fit several conversations, nothing happens: show the candidates and ask which one. Tell the person what happened, including the note counts. " +
	"When they ask not to keep this conversation, call remove_on_leave with no words: it is removed when they leave it and can be brought back for 7 days; " +
	"keep_on_leave takes that back. For these two, tell the person the result's said line."

func parseRemoveConversation(call provider.ToolCall) (RemoveConversationArgs, error) {
	var args RemoveConversationArgs
	if call.Name != "remove_conversation" || json.Unmarshal(call.Arguments, &args) != nil {
		return args, tools.ErrArguments
	}
	switch args.Action {
	case RemoveFind, RemoveRemove, RemoveRestore, RemoveDeleteNow:
		if (args.Words == "") != (args.Conversation == "") {
			return args, nil
		}
	case RemoveOnLeave, KeepOnLeave:
		if args.Words == "" && args.Conversation == "" {
			return args, nil
		}
	}
	return args, tools.ErrArguments
}

func BindRemoveConversation[I any](base registry.Snapshot[I, tools.Assessment], removal ConversationRemoval) (registry.Snapshot[I, tools.Assessment], error) {
	const name = "remove_conversation"
	var example I
	return base.Extend(example, registry.Spec[I, tools.Assessment]{
		Name: name, Source: registry.Source{Kind: registry.Builtin, ID: "loop"}, Item: p.ItemTool, Effects: registry.Write | registry.Irreversible,
		Factory: func(I) (registry.Operation, bool) {
			return registry.Operation{
				Tool: provider.Tool{Name: name, Description: removeConversationDescription, Parameters: json.RawMessage(removeConversationSchema)},
				Validate: func(call provider.ToolCall) error {
					_, err := parseRemoveConversation(call)
					return err
				},
				Run: func(ctx context.Context, call provider.ToolCall) (string, error) {
					args, err := parseRemoveConversation(call)
					if err != nil {
						return "", err
					}
					out, err := removal.Run(ctx, call.ID, args)
					if err != nil {
						return "", err
					}
					data, err := json.Marshal(out)
					return string(data), err
				},
			}, true
		},
		Assess: func(_ context.Context, _ I, call provider.ToolCall) registry.Assessment[tools.Assessment] {
			return registry.Assessment[tools.Assessment]{Facts: tools.Assessment{Actions: RemoveConversationActions(removal, call)}}
		},
	})
}

func RemoveConversationActions(removal ConversationRemoval, call provider.ToolCall) []tools.Action {
	args, err := parseRemoveConversation(call)
	if err != nil || args.Action != RemoveDeleteNow || args.Conversation == "" {
		return nil
	}
	summary := "Delete a saved conversation for good"
	if title := removal.Title(args.Conversation); title != "" {
		summary = "Delete the conversation " + strconv.Quote(title) + " for good"
	}
	if runes := []rune(summary); len(runes) > 120 {
		summary = string(runes[:119]) + "…"
	}
	return []tools.Action{{Class: tools.ConversationDelete, Summary: summary,
		Targets: []tools.ActionTarget{{Kind: "conversation", Value: args.Conversation}}}}
}
