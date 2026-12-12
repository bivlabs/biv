package videolook

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image/jpeg"
	"io"
	"math"
)

type wire struct {
	Kind     Kind      `json:"kind"`
	Duration *float64  `json:"duration"`
	Times    []float64 `json:"times"`
	Sheets   []string  `json:"sheets"`
}

var refusals = map[Kind]bool{UnsupportedFormat: true, Damaged: true, Protected: true, NoVideo: true, OutsideClip: true}

func decode(out []byte) (Look, error) {
	failed := Look{Kind: ReaderFailed}
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.DisallowUnknownFields()
	var w wire
	if dec.Decode(&w) != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
		return failed, nil
	}
	if refusals[w.Kind] {
		if w.Duration != nil || w.Times != nil || w.Sheets != nil {
			return failed, nil
		}
		return Look{Kind: w.Kind}, nil
	}
	if w.Kind != OK || w.Duration == nil || !(*w.Duration > 0) || math.IsInf(*w.Duration, 0) ||
		len(w.Times) == 0 || len(w.Times) > MaxMoments || len(w.Sheets) > MaxSheets ||
		len(w.Sheets) != (len(w.Times)+PerSheet-1)/PerSheet {
		return failed, nil
	}
	for i, t := range w.Times {
		if !(t >= 0 && t <= *w.Duration) || i > 0 && !(t > w.Times[i-1]) {
			return failed, nil
		}
	}
	look := Look{Kind: OK, Duration: *w.Duration, Times: w.Times}
	for _, encoded := range w.Sheets {
		if base64.StdEncoding.DecodedLen(len(encoded)) > MaxSheetBytes+2 {
			return failed, nil
		}
		sheet, err := base64.StdEncoding.Strict().DecodeString(encoded)
		if err != nil || len(sheet) > MaxSheetBytes {
			return failed, nil
		}
		config, err := jpeg.DecodeConfig(bytes.NewReader(sheet))
		if err != nil || config.Width < 1 || config.Height < 1 || config.Width > MaxSheetEdge || config.Height > MaxSheetEdge {
			return failed, nil
		}
		if _, err := jpeg.Decode(bytes.NewReader(sheet)); err != nil {
			return failed, nil
		}
		look.Sheets = append(look.Sheets, sheet)
	}
	return look, nil
}
