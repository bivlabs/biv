package runstate

import "errors"

type RunID string
type SessionID string

const IDPattern = `^[A-Za-z0-9_-]{1,80}$`

var (
	ErrInvalid = errors.New("invalid run request")
	ErrClosed  = errors.New("core is shutting down")
)
