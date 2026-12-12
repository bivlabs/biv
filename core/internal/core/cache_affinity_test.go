package core

import (
	"crypto/sha256"
	"fmt"
	"testing"
)

func TestCacheAffinityRetainsLegacyIndependentAndChildSessions(t *testing.T) {
	for _, child := range []bool{false, true} {
		t.Run(fmt.Sprint(child), func(t *testing.T) {
			run := Run{SessionID: "session"}
			if child {
				run.ParentRunID = "parent"
				run.Request.Goal = &GoalReference{ID: "goal", OperationID: "operation"}
			}
			got, err := cacheAffinity(run, "tool-contract")
			want := fmt.Sprintf("%x", sha256.Sum256([]byte("biv-core:v1:session")))
			if err != nil || got != want {
				t.Fatalf("legacy session affinity changed: got %q, want %q, err=%v", got, want, err)
			}
			run.SessionID = "different-session"
			other, err := cacheAffinity(run, "tool-contract")
			if err != nil || other == got {
				t.Fatalf("distinct legacy sessions shared affinity: %q, err=%v", other, err)
			}
		})
	}
}
