package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
)

type LoopRequest struct {
	Version int `json:"version" wirevalues:"[1]"`
	Reads   int `json:"reads" wirevalues:"[0,2,4,8]"`
}

func (r LoopRequest) Validate() error {
	if r.Version != 1 {
		return errors.New("loop requires version 1")
	}
	switch r.Reads {
	case 0, 2, 4, 8:
		return nil
	default:
		return errors.New("loop reads must be 0, 2, 4 or 8")
	}
}

func (r *LoopRequest) UnmarshalJSON(data []byte) error {
	d := json.NewDecoder(bytes.NewReader(data))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return errors.New("loop requires an object")
	}
	var version, reads *int
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return err
		}
		var field **int
		switch key {
		case "version":
			field = &version
		case "reads":
			field = &reads
		default:
			return errors.New("unknown loop field")
		}
		if *field != nil || d.Decode(field) != nil || *field == nil {
			return errors.New("loop fields must be distinct integers")
		}
	}
	if version == nil || reads == nil {
		return errors.New("loop requires both version and reads")
	}
	value := LoopRequest{Version: *version, Reads: *reads}
	if err := value.Validate(); err != nil {
		return err
	}
	*r = value
	return nil
}
