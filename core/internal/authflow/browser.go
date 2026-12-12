package authflow

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
)

const (
	BrowserOpened = "opened"
	BrowserFailed = "failed"
)

func OpenURL(ctx context.Context, url string) error {
	if runtime.GOOS != "darwin" {
		return errors.New("opening a browser is not supported on this platform")
	}
	return exec.CommandContext(ctx, "/usr/bin/open", url).Run()
}
