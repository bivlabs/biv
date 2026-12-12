package looprules

import (
	"crypto/sha256"
	"fmt"
	"slices"
)

func ConfirmsFirst(b Brief) bool {
	return b.Kind == Change && (b.Scale == Feature || b.Scale == NewProduct)
}

func ConfirmKey(b Brief) string {
	h := sha256.New()
	if b.GoalID != "" {
		fmt.Fprintf(h, "goal %q %q", b.GoalID, slices.Sorted(slices.Values(b.FinishIDs)))
	} else {
		fmt.Fprintf(h, "words %q %q %q %q", b.Goal, b.ForWhom, b.DoneWhen, b.Later)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}
