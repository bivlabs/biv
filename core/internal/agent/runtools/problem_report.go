package runtools

import (
	"context"
	"encoding/json"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	p "github.com/bivlabs/biv/core/protocol"
)

const ProblemReportNothing = "nothing_to_report"

type ProblemReportArgs struct {
	Words string `json:"words,omitempty"`
}

type ProblemReportResult struct {
	File            string         `json:"file,omitempty"`
	Turn            string         `json:"turn,omitempty"`
	State           string         `json:"state,omitempty"`
	FailureSeen     bool           `json:"failure_seen"`
	FailureCategory string         `json:"failure_category,omitempty"`
	FailureReason   string         `json:"failure_reason,omitempty"`
	Masked          p.ExportMasked `json:"masked"`
	Sent            bool           `json:"sent"`
	Refused         string         `json:"refused,omitempty"`
}

const problemReportMaxWords = 2000

const problemReportSchema = `{"type":"object","properties":{"words":{"type":"string","maxLength":2000}},"additionalProperties":false}`

const problemReportDescription = "Use only when the person says something went wrong and asks for a problem report; never on your own. " +
	"Pass their own words about what went wrong, if they gave any. Biv writes a report of this conversation's last finished turn " +
	"into a new private file in this folder, with secrets masked, and sends it nowhere. " +
	"Then tell the person in one plain line where the file is and that it was sent nowhere."

func parseProblemReport(call provider.ToolCall) (ProblemReportArgs, error) {
	var args ProblemReportArgs
	var fields map[string]json.RawMessage
	if call.Name != "write_problem_report" || json.Unmarshal(call.Arguments, &fields) != nil || json.Unmarshal(call.Arguments, &args) != nil {
		return args, tools.ErrArguments
	}
	for key := range fields {
		if key != "words" {
			return args, tools.ErrArguments
		}
	}
	if !utf8.ValidString(args.Words) || utf8.RuneCountInString(args.Words) > problemReportMaxWords {
		return args, tools.ErrArguments
	}
	return args, nil
}

func BindProblemReport[I any](base registry.Snapshot[I, tools.Assessment], write func(context.Context, ProblemReportArgs) (ProblemReportResult, error)) (registry.Snapshot[I, tools.Assessment], error) {
	const name = "write_problem_report"
	var example I
	return base.Extend(example, registry.Spec[I, tools.Assessment]{
		Name: name, Source: registry.Source{Kind: registry.Builtin, ID: "loop"}, Item: p.ItemTool, Effects: registry.Write,
		Factory: func(I) (registry.Operation, bool) {
			return registry.Operation{
				Tool: provider.Tool{Name: name, Description: problemReportDescription, Parameters: json.RawMessage(problemReportSchema)},
				Validate: func(call provider.ToolCall) error {
					_, err := parseProblemReport(call)
					return err
				},
				Run: func(ctx context.Context, call provider.ToolCall) (string, error) {
					args, err := parseProblemReport(call)
					if err != nil {
						return "", err
					}
					out, err := write(ctx, args)
					if err != nil {
						return "", err
					}
					data, err := json.Marshal(out)
					return string(data), err
				},
			}, true
		},
	})
}
