package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

func goalStep(ctx context.Context, streams Streams) error {
	token, err := goalPolicyCapability(ctx)
	if err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(streams.In, protocol.GoalPolicyMaxBytes+1))
	if err != nil {
		return err
	}
	if len(data) > protocol.GoalPolicyMaxBytes {
		return fmt.Errorf("goal policy input exceeds 2 MiB")
	}
	var input protocol.GoalPolicyInput
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&input); err != nil {
		return fmt.Errorf("read goal policy input: %w", err)
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return fmt.Errorf("goal-step requires exactly one JSON input")
	}
	if input.Version != 1 || !filepath.IsAbs(input.CoreSocket) || filepath.Clean(input.CoreSocket) != input.CoreSocket {
		return fmt.Errorf("goal-step requires version 1 and an explicit absolute core_socket")
	}
	decision, err := client.NewWithToken(input.CoreSocket, token).GoalStep(ctx, input.Goal)
	if err != nil {
		if bytes.Contains([]byte(err.Error()), []byte(token)) {
			return errors.New("goal policy request failed")
		}
		return err
	}
	encoded, err := json.Marshal(decision)
	if err != nil || bytes.Contains(encoded, []byte(token)) {
		return errors.New("goal policy decision contains private capability data")
	}
	return (command{io: streams}).print(decision)
}

func goalPolicyCapability(ctx context.Context) (string, error) {
	const invalid = "goal-step requires a private policy capability descriptor"
	fd, err := strconv.Atoi(os.Getenv("BIV_CORE_POLICY_CAPABILITY_FD"))
	if err != nil || fd < 3 {
		return "", errors.New(invalid)
	}
	syscall.CloseOnExec(fd)
	if err := syscall.SetNonblock(fd, true); err != nil {
		return "", errors.New(invalid)
	}
	file := os.NewFile(uintptr(fd), "policy capability")
	if file == nil {
		return "", errors.New(invalid)
	}
	defer file.Close()
	deadline := time.Now().Add(20 * time.Second)
	if until, ok := ctx.Deadline(); ok && until.Before(deadline) {
		deadline = until
	}
	if err := file.SetReadDeadline(deadline); err != nil {
		return "", errors.New(invalid)
	}
	stop := context.AfterFunc(ctx, func() { _ = file.Close() })
	defer stop()
	const limit = 256
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || len(data) == 0 || len(data) > limit {
		return "", errors.New(invalid)
	}
	for _, c := range data {
		if c < 33 || c > 126 {
			return "", errors.New(invalid)
		}
	}
	return string(data), nil
}
