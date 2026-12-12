package cli

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"

	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

type openError struct {
	kind, text string
	cause      error
}

func (e *openError) Error() string { return e.text }
func (e *openError) Unwrap() error { return e.cause }

const doctorStep = "Run 'biv doctor' to see what is wrong."

func openFault(err error, socket string) error {
	var (
		prepare *activation.PreparationError
		conn    *client.ConnectionError
		dial    *net.OpError
		refusal *client.HTTPError
		syn     *json.SyntaxError
		typ     *json.UnmarshalTypeError
	)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled):
		return &openError{cause: err, kind: "stopped", text: "Stopped before Biv opened."}
	case errors.Is(err, activation.ErrCapability):
		return &openError{cause: err, kind: "key", text: "Biv has no valid key for this Biv Core, so it did not open.\nThe key is issued when Biv Core is installed. " + doctorStep}
	case errors.Is(err, activation.ErrBuildChanged):
		return &openError{cause: err, kind: "changed", text: "Biv Core changed after it was registered for Biv, so Biv did not start it.\nThe new build has to be registered first, as at install."}
	case errors.As(err, &prepare):
		return &openError{cause: err, kind: "unstarted", text: "Biv Core could not be started, so Biv did not open.\n" + doctorStep}
	case errors.Is(err, context.DeadlineExceeded):
		return &openError{cause: err, kind: "timeout", text: "Biv Core did not answer in time, so Biv did not open.\n" + doctorStep}
	case errors.As(err, &conn), errors.As(err, &dial) && dial.Op == "dial":
		return &openError{cause: err, kind: "unreachable", text: "Biv Core is not answering at " + socket + ", so Biv did not open.\n" + doctorStep}
	case errors.As(err, &refusal) && refusal.Status == http.StatusUnauthorized:
		return &openError{cause: err, kind: "key", text: "Biv Core did not accept Biv's key, so Biv did not open.\nThe key is issued when Biv Core is installed. " + doctorStep}
	case errors.As(err, &refusal):
		return &openError{cause: err, kind: "refused", text: "Biv Core refused Biv's request, so Biv did not open.\n" + doctorStep}
	case errors.Is(err, protocol.ErrProtocol), errors.As(err, &syn), errors.As(err, &typ):
		return &openError{cause: err, kind: "unreadable", text: "Biv Core's answer could not be read, so Biv did not open; the two may be different versions.\n" + doctorStep}
	}
	return err
}

func registrationFault(err error, path string) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return openFault(err, "")
	}
	return &openError{cause: err, kind: "registration", text: "Biv's engine registration (" + path + ") cannot be used, so Biv did not open.\nbiv setup writes it again. " + doctorStep}
}

func interactive(s Streams) bool {
	in, out := any(s.In), any(s.Out)
	if s.In == nil {
		in = os.Stdin
	}
	if s.Out == nil {
		out = os.Stdout
	}
	for _, stream := range []any{in, out} {
		if f, ok := stream.(*os.File); ok && !isTerminal(f) {
			return false
		}
	}
	return true
}

var errNoTerminal = &openError{kind: "terminal", text: "Biv opens its screen only in a terminal, and stdin or stdout here is not one.\nWithout a terminal, use its commands, such as 'biv run' and 'biv status'; 'biv help' lists them."}
