package cli

import (
	"context"
	"io"

	"github.com/bivlabs/biv/internal/screen"
)

func SetOpenScreen(open func(context.Context, screen.Options) error) (restore func()) {
	before := openScreen
	openScreen = func(ctx context.Context, opts screen.Options, _ io.Reader, _ io.Writer) error {
		if _, err := screen.Open(ctx, opts); err != nil {
			return err
		}
		return open(ctx, opts)
	}
	return func() { openScreen = before }
}
