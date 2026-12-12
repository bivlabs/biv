//go:build go1.27

package protocolbench

import json "encoding/json/v2"

const hasV2 = true

func marshalParams(v any) ([]byte, error)   { return json.Marshal(v) }
func unmarshalParams(b []byte, v any) error { return json.Unmarshal(b, v) }
