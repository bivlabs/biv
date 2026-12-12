package cli

import (
	"errors"
	"net/http"

	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

const (
	ExitCompleted   = 0
	ExitError       = 1
	ExitUsage       = 2
	ExitUnreachable = 3
	ExitUnsupported = 4
	ExitRefused     = 5
	ExitRunEnded    = 6
	ExitNeedsAnswer = 7
)

var errCodeMapUnsupported = errors.New("execution service does not support " + protocol.CodeMapFeature)

var unsupported = []error{errCodeMapUnsupported, errSetupNeedsBivCore}

func ExitCode(err error) int {
	var printErr *printError
	if errors.As(err, &printErr) {
		return printErr.code
	}
	var (
		wait    *QuestionWait
		ended   *RunError
		option  *optionError
		refusal *client.HTTPError
		conn    *client.ConnectionError
		prepare *activation.PreparationError
		open    *openError
	)
	var busy *activation.SetupBusyError
	switch {
	case err == nil:
		return ExitCompleted
	case errors.As(err, &busy):
		return ExitRefused
	case errors.As(err, &wait):
		return ExitNeedsAnswer
	case errors.As(err, &ended):
		if ended.State == protocol.Failed || ended.State == protocol.Cancelled || ended.State == protocol.Interrupted {
			return ExitRunEnded
		}
		return ExitError
	case errors.Is(err, errUsage), errors.As(err, &option), errors.Is(err, protocol.ErrInvalid):
		return ExitUsage
	}
	for _, missing := range unsupported {
		if errors.Is(err, missing) {
			return ExitUnsupported
		}
	}
	switch {
	case errors.Is(err, errTermsNotAccepted):
		return ExitRefused
	case errors.Is(err, activation.ErrNotSetUp):
		return ExitUnreachable
	case errors.As(err, &refusal) && refusal.Status == http.StatusNotImplemented:
		return ExitUnsupported
	case errors.As(err, &refusal) && refusal.Status >= 400 && refusal.Status < 500:
		return ExitRefused
	case errors.As(err, &refusal) && refusal.Status >= 500:
		return ExitUnreachable
	case errors.As(err, &conn), errors.As(err, &prepare), errors.As(err, &open),
		errors.Is(err, activation.ErrCapability), errors.Is(err, activation.ErrBuildChanged):
		return ExitUnreachable
	}
	return ExitError
}
