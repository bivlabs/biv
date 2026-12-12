package activation

import (
	"context"
	"errors"
)

func SetupPython(ctx context.Context, registration Registration, fetch bool) (map[string]string, error) {
	args := []string{"python", "--json"}
	if fetch {
		args = append(args, "--fetch")
	}
	states, err := runDeps(ctx, registration, args...)
	if states == nil {
		return nil, err
	}
	switch states["python"] {
	case "ready", "unavailable", "unsupported":
	case "missing":
		if states["version"] == "" || states["megabytes"] == "" {
			return nil, errors.New("incomplete dependency report")
		}
	default:
		return nil, errors.New("incomplete dependency report")
	}
	return states, err
}
