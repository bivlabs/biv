package runtools

import (
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/tools"
)

const SaveNameMax = 60

const (
	SaveBefore = "before_this_request"
	SaveAfter  = "after_this_request"
)

type SaveNameArgs struct {
	Name string `json:"name"`
	At   string `json:"at"`
}

type NamedSave struct {
	Name   string    `json:"name"`
	TurnID string    `json:"turn_id"`
	Time   time.Time `json:"time,omitzero"`
	At     string    `json:"at"`
	Here   bool      `json:"here"`
}

func (a SaveNameArgs) Kept() (SaveNameArgs, error) {
	switch a.At {
	case "":
		a.At = SaveBefore
	case SaveBefore, SaveAfter:
	default:
		return SaveNameArgs{}, fmt.Errorf("%w: at is %s or %s", tools.ErrArguments, SaveBefore, SaveAfter)
	}
	if !utf8.ValidString(a.Name) || strings.ContainsFunc(a.Name, unicode.IsControl) {
		return SaveNameArgs{}, fmt.Errorf("%w: a save point name has no control characters", tools.ErrArguments)
	}
	a.Name = strings.Join(strings.Fields(a.Name), " ")
	if n := utf8.RuneCountInString(a.Name); n == 0 || n > SaveNameMax {
		return SaveNameArgs{}, fmt.Errorf("%w: a save point name has 1 to %d characters", tools.ErrArguments, SaveNameMax)
	}
	return a, nil
}

func SameSaveName(a, b string) bool {
	return strings.EqualFold(a, b)
}
