package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"unicode/utf8"
)

type WorkDispositionRequest struct {
	Version int         `json:"version"`
	Resume  *PendingRef `json:"resume,omitempty"`
}

type PendingRef struct {
	RunID           string `json:"run_id"`
	ReceiptSequence uint64 `json:"receipt_sequence"`
	ReceiptSHA256   string `json:"receipt_sha256"`
	ItemIndex       int    `json:"item_index"`
}

func (p PendingRef) valid() bool {
	return safeID.MatchString(p.RunID) && p.ReceiptSequence > 0 && GoalDigest(p.ReceiptSHA256) && p.ItemIndex >= 0 && p.ItemIndex < 16
}

func (w WorkDispositionRequest) valid() bool {
	return w.Version == 1 && (w.Resume == nil || w.Resume.valid())
}

func (r Request) OrdinaryWork() bool {
	return (r.Mode == "work" || r.Mode == "plan") && r.Goal == nil && r.ReviewReference == nil &&
		r.MemoryExtraction == nil && r.MemoryGate == nil && len(r.Checks) == 0 && r.Import == nil &&
		r.SourceRunID == "" && r.SourceSequence == 0
}

func (w *WorkDispositionRequest) UnmarshalJSON(data []byte) error {
	type wire WorkDispositionRequest
	var fields wire
	if err := decodeWorkWire(data, &fields); err != nil {
		return fmt.Errorf("%w: work_disposition: %v", ErrInvalid, err)
	}
	value := WorkDispositionRequest(fields)
	if !value.valid() {
		return fmt.Errorf("%w: invalid work disposition version or resume", ErrInvalid)
	}
	*w = value
	return nil
}

func WorkDispositionInRequest(data []byte) (*WorkDispositionRequest, error) {
	raw, err := workMember(data, "work_disposition")
	if err != nil || raw == nil {
		return nil, err
	}
	var r Request
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, err
	}
	if !r.OrdinaryWork() || r.WorkDisposition.Resume != nil && r.Fork != nil {
		return nil, fmt.Errorf("%w: negotiation on an ineligible request", ErrInvalid)
	}
	return &r.WorkDisposition, nil
}

func workMember(data []byte, name string) (json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(data))
	t, err := d.Token()
	if err != nil || t != json.Delim('{') {
		return nil, fmt.Errorf("expected object for %s", name)
	}
	var found json.RawMessage
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return nil, err
		}
		var value json.RawMessage
		if err := d.Decode(&value); err != nil {
			return nil, err
		}
		if strings.EqualFold(key.(string), name) {
			if key != name || found != nil {
				return nil, fmt.Errorf("ambiguous %s", name)
			}
			found = value
		}
	}
	if _, err := d.Token(); err != nil {
		return nil, err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("trailing JSON after %s", name)
	}
	return found, nil
}

func decodeWorkWire[T any](data []byte, result *T) error {
	if !utf8.Valid(data) {
		return fmt.Errorf("invalid UTF-8")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if err := workShape(d, reflect.TypeFor[T](), false); err != nil {
		return err
	}
	return json.Unmarshal(data, result)
}

func workShape(d *json.Decoder, typ reflect.Type, optional bool) error {
	if typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	t, err := d.Token()
	if err != nil {
		return err
	}
	if t == nil {
		return fmt.Errorf("null %s", typ)
	}
	switch typ.Kind() {
	case reflect.Struct:
		if t != json.Delim('{') {
			return fmt.Errorf("expected %s object", typ)
		}
		seen := make(map[string]bool)
		for d.More() {
			k, err := d.Token()
			if err != nil {
				return err
			}
			name, ok := k.(string)
			if !ok || seen[name] {
				return fmt.Errorf("duplicate or invalid key in %s", typ)
			}
			var ft reflect.Type
			var omit bool
			for f := range typ.Fields() {
				key, options, _ := strings.Cut(f.Tag.Get("json"), ",")
				if key == name {
					ft = f.Type
					omit = options == "omitempty"
					break
				}
			}
			if ft == nil {
				return fmt.Errorf("unknown field %q in %s", name, typ)
			}
			seen[name] = true
			if err := workShape(d, ft, omit); err != nil {
				return err
			}
		}
		for f := range typ.Fields() {
			name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
			if opts != "omitempty" && !seen[name] {
				return fmt.Errorf("missing %s.%s", typ, name)
			}
		}
	case reflect.Slice:
		if t != json.Delim('[') {
			return fmt.Errorf("expected array for %s", typ)
		}
		for d.More() {
			if err := workShape(d, typ.Elem(), false); err != nil {
				return err
			}
		}
	default:
		if optional && (t == "" || typ.Kind() == reflect.Uint64 && t == json.Number("0")) {
			return fmt.Errorf("empty optional %s", typ)
		}
		if _, nested := t.(json.Delim); nested {
			return fmt.Errorf("expected scalar for %s", typ)
		}
		return nil
	}
	_, err = d.Token()
	return err
}
