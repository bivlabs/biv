package cli

import (
	"os"
	"strings"
	"testing"
)

func ServeEnvKeep(t *testing.T) {
	t.Helper()
	saved := os.Environ()
	t.Cleanup(func() {
		os.Clearenv()
		for _, entry := range saved {
			name, value, _ := strings.Cut(entry, "=")
			if err := os.Setenv(name, value); err != nil {
				t.Error(err)
			}
		}
	})
	t.Setenv("HOME", t.TempDir())
}
