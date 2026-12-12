package core

import (
	"errors"
	"fmt"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestMemoryUpdateArgumentCase(t *testing.T) {
	for _, tc := range []struct{ args, reason string }{
		{`{"scope":"user"}`, "memory writes are not granted"},
		{`{"SCOPE":"user"}`, `json: unknown field "SCOPE"`},
		{`{"metadata":{"sources":[{"SHA256":"x"}]},"metadata":{}}`, `json: unknown field "SHA256"`},
	} {
		_, err := (runTools{}).memoryTool(t.Context(), provider.ToolCall{Name: "memory_update", Arguments: []byte(tc.args)})
		if !errors.Is(err, ErrInvalid) || err.Error() != fmt.Sprintf("%s: %s", ErrInvalid, tc.reason) {
			t.Errorf("%s: got %v, want %s", tc.args, err, tc.reason)
		}
	}
}
