package protocol

import (
	"fmt"
	"strings"
)

func validateExecutionPath(path *string) error {
	if path != nil && (len(*path) > 32<<10 || strings.ContainsAny(*path, "\x00\r\n")) {
		return fmt.Errorf("%w: execution_path must be within 32 KiB without NUL or line breaks", ErrInvalid)
	}
	return nil
}
