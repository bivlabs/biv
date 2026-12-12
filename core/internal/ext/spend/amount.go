package spend

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

const (
	PriceKey = "fyi.biv/price"
	SpentKey = "fyi.biv/spent"
)

var (
	decimal  = regexp.MustCompile(`^(0|[1-9][0-9]{0,11})(\.([0-9]{1,6}))?$`)
	currency = regexp.MustCompile(`^[A-Z]{3}$`)
)

type Amount struct {
	Micros   int64
	Currency string
}

func ParseAmount(value, code string) (Amount, error) {
	m := decimal.FindStringSubmatch(value)
	if m == nil || !currency.MatchString(code) {
		return Amount{}, errors.New("an amount is a plain decimal with at most six places and a three-letter currency code")
	}
	whole, _ := strconv.ParseInt(m[1], 10, 64)
	frac, _ := strconv.ParseInt((m[3] + "000000")[:6], 10, 64)
	return Amount{whole*1_000_000 + frac, code}, nil
}

func (a Amount) decimal() string {
	s := fmt.Sprintf("%d.%06d", a.Micros/1_000_000, a.Micros%1_000_000)
	for strings.HasSuffix(s, "0") && len(s)-strings.IndexByte(s, '.') > 3 {
		s = s[:len(s)-1]
	}
	return s
}

func (a Amount) String() string { return a.decimal() + " " + a.Currency }

func (a Amount) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Amount   string `json:"amount"`
		Currency string `json:"currency"`
	}{a.decimal(), a.Currency})
}

func (a *Amount) UnmarshalJSON(data []byte) error {
	var w struct {
		Amount   json.Number `json:"amount"`
		Currency string      `json:"currency"`
	}
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	v, err := ParseAmount(string(w.Amount), w.Currency)
	if err != nil {
		return err
	}
	*a = v
	return nil
}

func FromMeta(meta json.RawMessage, key string) *Amount {
	var fields map[string]json.RawMessage
	var a Amount
	if json.Unmarshal(meta, &fields) != nil || fields[key] == nil || json.Unmarshal(fields[key], &a) != nil {
		return nil
	}
	return &a
}
