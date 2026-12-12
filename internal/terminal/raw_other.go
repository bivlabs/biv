//go:build !darwin

package terminal

import (
	"errors"
	"os"
)

func openLocalTerminal(*os.File) (*localTerminal, error) {
	return nil, errors.New("interactive terminal attachment is currently supported on macOS only")
}
