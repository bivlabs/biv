package screen

import (
	"context"

	"github.com/bivlabs/biv/core/protocol"
)

type Sink func(protocol.ComputerNotice) error

func (s Sink) Emit(event, subject, outcome string) error {
	if s == nil {
		return nil
	}
	return s(protocol.ComputerNotice{Event: event, Subject: subject, Outcome: outcome})
}

type questionKey struct{}

func Question(ctx context.Context, event, subject string) context.Context {
	return context.WithValue(ctx, questionKey{}, &protocol.ComputerNotice{Event: event, Subject: subject})
}

func QuestionNotice(ctx context.Context) *protocol.ComputerNotice {
	n, _ := ctx.Value(questionKey{}).(*protocol.ComputerNotice)
	return n
}
