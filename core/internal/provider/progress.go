package provider

import "context"

type Progress struct {
	Kind   string
	Text   string
	CallID string
	Name   string
}

const (
	ProgressThinking     = "thinking"
	ProgressToolCall     = "tool_call"
	ProgressToolCallDone = "tool_call_done"
)

type progressKey struct{}

func WithProgress(ctx context.Context, sink func(Progress) error) context.Context {
	return context.WithValue(ctx, progressKey{}, sink)
}

func ReportProgress(ctx context.Context, progress Progress) error {
	sink, _ := ctx.Value(progressKey{}).(func(Progress) error)
	if sink == nil {
		return nil
	}
	return sink(progress)
}
