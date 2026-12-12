package decisions

import (
	"errors"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/runstate"
)

func TestApprovalDigest(t *testing.T) {
	call := provider.ToolCall{ID: "call-42", Name: "write_file", Arguments: []byte(`{ "path": "note.txt", "content": "a<b&c" }`)}
	got, err := ApprovalDigest("/workspace/project", call)
	if err != nil {
		t.Fatal(err)
	}
	const want = "96dcd7f992a049da763c154801c0cd830d83954176301279d151e1e85be82c1e"
	if got != want {
		t.Fatalf("approval digest = %s, want %s", got, want)
	}
}

func TestApprovalDigestSizeLimit(t *testing.T) {
	call := provider.ToolCall{ID: "a", Name: "b", Arguments: []byte(`{}`)}
	const envelope = `{"workspace":"","tool_call":{"id":"a","name":"b","arguments":{}}}`
	workspace := strings.Repeat("x", (4<<20)-len(envelope))
	if _, err := ApprovalDigest(workspace, call); err != nil {
		t.Fatalf("exactly 4 MiB: %v", err)
	}
	if _, err := ApprovalDigest(workspace+"x", call); !errors.Is(err, runstate.ErrInvalid) {
		t.Fatalf("one byte over 4 MiB: got %v, want ErrInvalid", err)
	}
}
