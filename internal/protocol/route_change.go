package protocol

import (
	"encoding/json"
	"fmt"
)

const SessionRouteChangeFeature = "runtime.session-route-change.v1"

type Route struct {
	Provider string `json:"provider"`
	Auth     string `json:"auth"`
	Model    string `json:"model"`
}

type RouteChange struct {
	From                  Route `json:"from"`
	To                    Route `json:"to"`
	AccountChanged        bool  `json:"account_changed"`
	DroppedProviderState  int   `json:"dropped_provider_state"`
	RestoredProviderState int   `json:"restored_provider_state"`
}

func DecodeRouteChange(event Event) (RouteChange, error) {
	var fields struct {
		Change *RouteChange `json:"route_change"`
	}
	if json.Unmarshal(event.raw, &fields) != nil || event.Kind != "context_route_changed" || fields.Change == nil ||
		fields.Change.To.Provider == "" || fields.Change.To.Model == "" || fields.Change.DroppedProviderState < 0 ||
		fields.Change.RestoredProviderState < 0 {
		return RouteChange{}, fmt.Errorf("%w: invalid route change record", ErrProtocol)
	}
	return *fields.Change, nil
}

type ProviderStateDrop struct {
	Dropped int `json:"dropped"`
}

func DecodeProviderStateDrop(event Event) (ProviderStateDrop, error) {
	var fields struct {
		Drop *ProviderStateDrop `json:"provider_state_drop"`
	}
	if json.Unmarshal(event.raw, &fields) != nil || event.Kind != "context_provider_state_dropped" ||
		fields.Drop == nil || fields.Drop.Dropped < 0 {
		return ProviderStateDrop{}, fmt.Errorf("%w: invalid provider state drop record", ErrProtocol)
	}
	return *fields.Drop, nil
}
