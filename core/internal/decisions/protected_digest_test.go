package decisions

import (
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

func TestProtectedDigestBindsPreimageAndChallenge(t *testing.T) {
	r := ApprovalRequest{ID: "id", Workspace: "/fixture", ToolCall: provider.ToolCall{ID: "c", Name: "file_batch", Arguments: []byte(`{}`)},
		Danger: &tools.Danger{Action: tools.Action{Class: "protected_file_batch", Targets: []tools.ActionTarget{{Kind: "source", Value: "a"}}}}}
	hash := func(run, state string) string {
		t.Helper()
		d, err := ProtectedDigest(run, r, state)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	original := hash("run", "state-1")
	if same := hash("run", "state-1"); same != original {
		t.Fatal(same, original)
	}
	if hash("run", "state-2") == original || hash("child", "state-1") == original {
		t.Fatal("state or subject was not bound")
	}
	r.ID = "other"
	if hash("run", "state-1") == original {
		t.Fatal("challenge was not bound")
	}
	r.ID = "id"
	r.Danger.Targets[0].Value = "b"
	if hash("run", "state-1") == original {
		t.Fatal("effective targets were not bound")
	}
}
