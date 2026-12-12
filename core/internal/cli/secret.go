package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

func (c command) secret(ctx context.Context, prompt string) (_ string, err error) {
	if input, ok := c.io.In.(*os.File); ok {
		info, statErr := input.Stat()
		if statErr != nil {
			return "", statErr
		}
		if info.Mode()&os.ModeCharDevice != 0 {
			tty, openErr := os.OpenFile("/dev/tty", os.O_RDWR, 0)
			if openErr != nil {
				return "", fmt.Errorf("pipe the secret through stdin or use --from-env")
			}
			defer func() { err = errors.Join(err, tty.Close()) }()
			get := exec.CommandContext(ctx, "/bin/stty", "-g")
			get.Stdin = tty
			settings, getErr := get.Output()
			if getErr != nil {
				return "", fmt.Errorf("read terminal settings: %w", getErr)
			}
			hide := exec.CommandContext(ctx, "/bin/stty", "-echo")
			hide.Stdin = tty
			if err := hide.Run(); err != nil {
				return "", fmt.Errorf("disable terminal echo: %w", err)
			}
			defer func() {
				restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
				defer cancel()
				restore := exec.CommandContext(restoreCtx, "/bin/stty", strings.TrimSpace(string(settings)))
				restore.Stdin = tty
				_, lineErr := fmt.Fprintln(c.io.Err)
				err = errors.Join(err, restore.Run(), lineErr)
			}()
			if _, err := fmt.Fprint(c.io.Err, prompt); err != nil {
				return "", err
			}
		}
	}
	var stop func() bool
	if input, ok := c.io.In.(io.ReadCloser); ok {
		stop = context.AfterFunc(ctx, func() {
			if err := input.Close(); err != nil {
				return
			}
		})
		defer stop()
	}
	line, readErr := bufio.NewReader(io.LimitReader(c.io.In, (1<<20)+1)).ReadString('\n')
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		return "", fmt.Errorf("read secret input: %w", readErr)
	}
	if len(line) > 1<<20 {
		return "", fmt.Errorf("secret input exceeds size limit")
	}
	return strings.TrimSpace(line), nil
}
