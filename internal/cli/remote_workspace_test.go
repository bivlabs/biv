package cli_test

import (
	"net/http"
	"sync/atomic"
	"testing"
)

func TestInvalidScreenWorkspaceNeverConnects(t *testing.T) {
	var calls atomic.Int32
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
	})
	path := "/remote/explicit core/workspace"
	for _, args := range [][]string{{"--workspace", ""}, {"--workspace", "relative"}, {"--workspace", path, "status"}} {
		if _, err := h.run(bounded(t), args...); err == nil {
			t.Fatalf("invalid global workspace accepted: %v", args)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("invalid workspace reached core")
	}
}
