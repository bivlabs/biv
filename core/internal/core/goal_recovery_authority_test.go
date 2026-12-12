package core_test

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
)

func TestGoalRecoveryOrdersRealAuthorityRevocationAgainstDurableControl(t *testing.T) {
	for _, revokeFirst := range []bool{true, false} {
		name := "commit first"
		if revokeFirst {
			name = "revoke first"
		}
		t.Run(name, func(t *testing.T) {
			f := newGoalRecoveryFixture(t)
			review := f.review(t, "ordered")
			before, err := f.engine.Goal(t.Context(), f.goal.ID)
			if err != nil {
				t.Fatal(err)
			}
			directory := filepath.Join(t.TempDir(), "authority")
			if err := control.Initialize(directory); err != nil {
				t.Fatal(err)
			}
			store, err := control.Open(directory)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := store.Close(); err != nil {
					t.Error(err)
				}
			})
			token, err := control.ReadOperatorToken(directory)
			if err != nil {
				t.Fatal(err)
			}
			operator, err := store.Authenticate(token)
			if err != nil {
				t.Fatal(err)
			}
			issued, err := store.Register(operator, control.Registration{
				RequestID: "ordered", ClientName: "recovery", Workspaces: []string{f.goal.Spec.Template.Workspace},
				Grants: []string{"read", "control", "write"}, ExpiresAt: time.Now().Add(time.Minute)})
			if err != nil {
				t.Fatal(err)
			}
			principal, err := store.Authenticate(issued.Token)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			revoked := make(chan error, 1)
			var durable atomic.Bool
			access := core.GoalRecoveryAccess{Commit: func(ctx context.Context, write func() error) error {
				if revokeFirst {
					if err := store.Revoke(operator, issued.Client.ID); err != nil {
						return err
					}
				}
				return principal.Commit(ctx, func() error {
					if !revokeFirst {
						started := make(chan struct{})
						go func() {
							close(started)
							err := store.Revoke(operator, issued.Client.ID)
							if err == nil && !durable.Load() {
								err = errors.New("revocation acknowledged before durable control")
							}
							revoked <- err
						}()
						<-started
					}
					if err := write(); err != nil {
						return err
					}
					durable.Store(true)
					return nil
				})
			}}

			receipt, err := f.engine.ChangeGoalWithAccess(ctx, f.goal.ID, f.resume("ordered-consume", review.ReviewID), access)

			if revokeFirst {
				after, readErr := f.engine.Goal(ctx, f.goal.ID)
				if !errors.Is(err, control.ErrRevoked) || readErr != nil || !reflect.DeepEqual(before, after) || durable.Load() {
					t.Fatalf("revocation-first changed goal or consumed proof: error=%v read=%v before=%+v after=%+v", err, readErr, before, after)
				}
			} else {
				if err != nil || receipt.Goal.Operation != nil || !reflect.DeepEqual(receipt.Goal.LastResult, f.goal.LastResult) {
					t.Fatalf("commit-first lost its durable interrupted receipt: %+v %v", receipt, err)
				}
				select {
				case err := <-revoked:
					if err != nil {
						t.Fatal(err)
					}
				case <-ctx.Done():
					t.Fatal("authority guard did not release", ctx.Err())
				}
			}
			if f.calls.Load() != 2 {
				t.Fatalf("authority ordering repeated an effect: %d", f.calls.Load())
			}
		})
	}
}
