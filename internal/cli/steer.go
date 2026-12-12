package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"path/filepath"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/attachments"
	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

func (c command) steer(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("steer", flag.ContinueOnError)
	var instruction protocol.Instruction
	flags.StringVar(&instruction.RequestID, "request-id", rand.Text(), "idempotency ID for this instruction")
	flags.StringVar(&instruction.Text, "text", "", "additional task instruction; existing grants and limits remain")
	stdin := flags.Bool("stdin", false, "read the instruction from stdin")
	var imagePaths []string
	flags.Func("image", "explicit local PNG/JPEG image for the next execution boundary; repeatable", func(path string) error {
		imagePaths = append(imagePaths, path)
		return nil
	})
	if err := parse(flags, args, c.io.Err); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if len(flags.Args()) != 1 || *stdin && instruction.Text != "" {
		return errUsage
	}
	if *stdin {
		data, err := io.ReadAll(io.LimitReader(c.io.In, (64<<10)+1))
		if err != nil {
			return fmt.Errorf("read instruction: %w", err)
		}
		instruction.Text = string(data)
	}
	if err := protocol.ValidateID(flags.Args()[0]); err != nil {
		return err
	}
	if len(imagePaths) > protocol.MaxImages {
		return fmt.Errorf("%w: at most eight images", protocol.ErrInvalid)
	}
	var files []attachments.File
	for _, path := range imagePaths {
		file, err := attachments.Read(ctx, path)
		if err != nil {
			return fmt.Errorf("read image %q: %w", path, err)
		}
		files = append(files, file)
		instruction.Images = append(instruction.Images, file.Ref)
	}
	if err := instruction.Validate(); err != nil {
		return err
	}
	var workspace string
	if len(files) > 0 {
		run, err := c.client.Snapshot(ctx, flags.Args()[0])
		if err != nil {
			return err
		}
		data, err := json.Marshal(run)
		if err != nil {
			return err
		}
		var view struct {
			Request struct {
				Workspace string `json:"workspace"`
			} `json:"request"`
		}
		if err := json.Unmarshal(data, &view); err != nil || !filepath.IsAbs(view.Request.Workspace) {
			return fmt.Errorf("%w: run has no absolute image workspace", protocol.ErrProtocol)
		}
		workspace = view.Request.Workspace
	}
	for i, file := range files {
		uploaded, err := c.client.UploadImage(ctx, workspace, file.Ref.Name, file.Data)
		if err != nil {
			return err
		}
		instruction.Images[i] = uploaded.ImageRef
	}
	receipt, err := c.client.Steer(ctx, flags.Args()[0], instruction)
	if err != nil {
		if state := steerRefusedState(ctx, c, flags.Args()[0], err); state != "" {
			if printErr := c.print(map[string]string{"run_id": flags.Args()[0], "request_id": instruction.RequestID, "state": string(state)}); printErr != nil {
				return errors.Join(err, printErr)
			}
		}
		return err
	}
	raw, err := receipt.MarshalJSON()
	if err != nil {
		return err
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) < 2 || raw[0] != '{' || raw[1] == '}' {
		return fmt.Errorf("%w: instruction receipt is not an object", protocol.ErrProtocol)
	}
	return c.print(json.RawMessage(`{"state":"` + string(p.SteerDelivered) + `",` + string(raw[1:])))
}

func steerRefusedState(ctx context.Context, c command, id string, err error) p.SteerDelivery {
	var refused *client.HTTPError
	if !errors.As(err, &refused) || refused.Status != http.StatusConflict {
		return ""
	}
	run, readErr := c.client.Snapshot(ctx, id)
	state := run.State
	var unknown *protocol.UnknownRunStateError
	if errors.As(readErr, &unknown) {
		state, readErr = unknown.State, nil
	}
	if readErr != nil {
		return ""
	}
	switch state {
	case protocol.Completed, protocol.Failed, protocol.Cancelled, protocol.Interrupted:
		return p.SteerNotTaken
	case "needs_answer", "answer_ready":
		return p.SteerNotNow
	}
	return ""
}
