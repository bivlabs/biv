package trust

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"
)

type Fingerprint string

func DefinitionFingerprint(definition json.RawMessage) (Fingerprint, error) {
	if !utf8.Valid(definition) || !json.Valid(definition) {
		return "", errors.New("invalid JSON extension definition")
	}
	dec := json.NewDecoder(bytes.NewReader(definition))
	dec.UseNumber()
	value, err := jsonValue(dec)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return Fingerprint(hex.EncodeToString(sum[:])), nil
}

func jsonValue(dec *json.Decoder) (any, error) {
	token, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch token {
	case json.Delim('{'):
		m := make(map[string]any)
		for dec.More() {
			key, err := dec.Token()
			if err != nil {
				return nil, err
			}
			k := key.(string)
			if _, exists := m[k]; exists {
				return nil, fmt.Errorf("duplicate extension definition key %q", k)
			}
			m[k], err = jsonValue(dec)
			if err != nil {
				return nil, err
			}
		}
		_, err = dec.Token()
		return m, err
	case json.Delim('['):
		a := make([]any, 0)
		for dec.More() {
			v, err := jsonValue(dec)
			if err != nil {
				return nil, err
			}
			a = append(a, v)
		}
		_, err = dec.Token()
		return a, err
	default:
		return token, nil
	}
}
