package runstate

import (
	"strings"
	"testing"
)

func TestValidSHA256(t *testing.T) {
	for _, tc := range []struct {
		value string
		valid bool
	}{{strings.Repeat("ab", 32), true}, {strings.Repeat("AB", 32), false}, {strings.Repeat("0", 63), false}, {strings.Repeat("g", 64), false}} {
		if ValidSHA256(tc.value) != tc.valid {
			t.Errorf("digest %q: want %t", tc.value, tc.valid)
		}
	}
}
