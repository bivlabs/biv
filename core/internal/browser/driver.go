package browser

import (
	"context"
	"strings"
)

type driver interface {
	call(context.Context, string, string, any, any) error
	eventStream() <-chan packet
	disconnected() <-chan struct{}
	fail(error)
	failure() error
	Close() error
}

type launchDriver func(context.Context, string, []string) (driver, error)

func launchPipe(ctx context.Context, executable string, args []string) (driver, error) {
	conn, err := startPipe(ctx, executable, args)
	if err != nil {
		return nil, err
	}
	return conn, nil
}

func (p *pipe) eventStream() <-chan packet    { return p.events }
func (p *pipe) disconnected() <-chan struct{} { return p.done }

func cdpGone(err error) bool {
	if err == nil {
		return false
	}
	text := err.Error()
	return strings.Contains(text, "No node") || strings.Contains(text, "Could not find node") ||
		strings.Contains(text, "does not belong to the document") || strings.Contains(text, "No target with given id") ||
		strings.Contains(text, "Session with given id not found")
}
