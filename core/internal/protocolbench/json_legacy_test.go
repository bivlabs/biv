//go:build !go1.27

package protocolbench

import "encoding/json"

const hasV2 = false

func marshalParams(v any) ([]byte, error)   { return json.Marshal(v) }
func unmarshalParams(b []byte, v any) error { return json.Unmarshal(b, v) }
