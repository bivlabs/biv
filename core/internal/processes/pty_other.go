//go:build !darwin

package processes

import (
	"fmt"
	"os"
)

func openPTY(cols, rows int) (*os.File, *os.File, error) {
	return nil, nil, fmt.Errorf("%w: PTY mode requires macOS", ErrInvalid)
}

func resizePTY(master *os.File, cols, rows int) error {
	return fmt.Errorf("%w: PTY mode requires macOS", ErrInvalid)
}

func privateTerminal(master *os.File) error {
	return fmt.Errorf("%w: private PTY input requires macOS", ErrInvalid)
}

func terminalEchoDisabled(master *os.File) (bool, error) {
	return false, fmt.Errorf("%w: PTY echo inspection requires macOS", ErrInvalid)
}
