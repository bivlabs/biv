package protocolschema

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sync"

	"github.com/bivlabs/biv/core/protocol"
	"github.com/google/jsonschema-go/jsonschema"
)

var validator = sync.OnceValues(func() (*jsonschema.Resolved, error) {
	d, err := generate()
	if err != nil {
		return nil, err
	}
	payloads := map[string]any{"error": node{"$ref": "#/$defs/Error"}}
	for method, m := range d.Methods {
		for _, kind := range []string{"params", "result"} {
			if ref := m[kind]; ref != nil {
				payloads[method+" "+kind] = ref
			}
		}
	}
	data, err := json.Marshal(node{"$schema": draft, "$defs": d.Defs, "type": "object",
		"properties": payloads, "additionalProperties": false})
	if err != nil {
		return nil, err
	}
	var root jsonschema.Schema
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	return root.Resolve(nil)
})

func Validate(method, kind string, data []byte) error {
	m, ok := protocol.Lookup(method)
	if !ok {
		return fmt.Errorf("unknown method %q", method)
	}
	var example any
	switch kind {
	case "params":
		example = m.Params
	case "result":
		example = m.Result
	case "error":
		if m.Kind != protocol.Request {
			return fmt.Errorf("%s has no error response", method)
		}
		return validatePayload("error", data)
	default:
		return fmt.Errorf("%s: unknown payload kind %q", method, kind)
	}
	if example == nil {
		return fmt.Errorf("%s has no %s", method, kind)
	}
	t := reflect.TypeOf(example)
	if err := json.Unmarshal(data, reflect.New(t).Interface()); err != nil {
		return fmt.Errorf("%s %s: %w", method, kind, err)
	}
	return validatePayload(method+" "+kind, data)
}

func validatePayload(selector string, data []byte) error {
	rs, err := validator()
	if err != nil {
		return err
	}
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	if err := rs.Validate(map[string]any{selector: value}); err != nil {
		return fmt.Errorf("%s: %w", selector, err)
	}
	return nil
}
