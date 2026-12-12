package computerhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

type Where struct {
	Placement  string `json:"placement"`
	Hosts      []App  `json:"hosts"`
	CoreBeside *bool  `json:"core_beside,omitempty"`
}

type App struct {
	BundleID string `json:"bundle_id"`
	Name     string `json:"name"`
}

func Placement(ctx context.Context, s Starter, program string) (Where, error) {
	out, err := s.Output(ctx, program, "--placement")
	if err != nil {
		return Where{}, err
	}
	var w Where
	if err := json.Unmarshal(out, &w); err != nil {
		return Where{}, fmt.Errorf("computerhost: placement: %w", err)
	}
	if w.Placement == "" {
		return Where{}, errors.New("computerhost: placement: no placement")
	}
	return w, nil
}
