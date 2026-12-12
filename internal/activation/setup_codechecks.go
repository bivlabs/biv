package activation

import (
	"context"
	"errors"
)

func SetupCodeChecks(ctx context.Context, registration Registration, languages []string, install bool) (map[string]string, error) {
	args := []string{"lsp", "install", "--json"}
	if !install {
		args = append(args, "--check")
	}
	states, err := runCore(ctx, registration, append(args, languages...)...)
	if states == nil {
		return nil, err
	}
	for _, language := range languages {
		switch states[language] {
		case "ready", "needs_tool", "not_managed":
		case "missing":
			if install {
				return nil, errors.New("incomplete code check report")
			}
		case "installed", "failed":
			if !install {
				return nil, errors.New("incomplete code check report")
			}
		default:
			return nil, errors.New("incomplete code check report")
		}
	}
	return states, err
}
