package lsp

import (
	"encoding/json"
	"fmt"
)

type diagnostic struct {
	version *int
	msg     wireMessage
}

func (s *session) publish(msg wireMessage) error {
	var params struct {
		URI         string          `json:"uri"`
		Version     *int            `json:"version"`
		Diagnostics json.RawMessage `json:"diagnostics"`
	}
	if err := json.Unmarshal(msg.Params, &params); err != nil || params.URI == "" ||
		len(params.Diagnostics) == 0 || params.Diagnostics[0] != '[' {
		return fmt.Errorf("%w: invalid publishDiagnostics params", ErrProtocol)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.docs[params.URI]
	if d == nil {
		return nil
	}
	matched := d.diag != nil && d.diag.version != nil && *d.diag.version == d.version
	if matched && (params.Version == nil || *params.Version != d.version) {
		return nil
	}
	if d.diag != nil && d.diag.version == nil && params.Version != nil && *params.Version != d.version {
		return nil
	}
	d.diag = &diagnostic{version: params.Version, msg: msg}
	close(d.changed)
	d.changed = make(chan struct{})
	return nil
}
