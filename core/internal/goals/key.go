package goals

import (
	"crypto/sha256"
	"fmt"
	"strings"
)

func Key(parts ...string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(parts, ":"))))
}
