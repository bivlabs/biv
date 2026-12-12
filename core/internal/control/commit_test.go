package control

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestPrincipalCommitOrdersRevocationAndReleasesAfterFailure(t *testing.T) {
	for _, scenario := range []string{"revoke first", "commit first", "append fails", "context cancelled"} {
		t.Run(scenario, func(t *testing.T) {
			f := setup(t)
			issued, principal := issue(t, f, request(f))
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			var written atomic.Bool
			failure := errors.New("fixture append failure")
			if scenario == "revoke first" {
				if err := f.store.Revoke(f.operator, issued.Client.ID); err != nil {
					t.Fatal(err)
				}
				err := principal.Commit(ctx, func() error { written.Store(true); return nil })
				if !errors.Is(err, ErrRevoked) || written.Load() {
					t.Fatalf("revocation lost to a later commit: %v written=%v", err, written.Load())
				}
				return
			}
			if scenario == "context cancelled" {
				cancel()
				err := principal.Commit(ctx, func() error { written.Store(true); return nil })
				if !errors.Is(err, context.Canceled) || written.Load() {
					t.Fatalf("cancelled request committed: %v written=%v", err, written.Load())
				}
				return
			}
			entered, proceed, revoking := make(chan struct{}), make(chan struct{}), make(chan struct{})
			committed, revoked := make(chan error, 1), make(chan error, 1)
			go func() {
				committed <- principal.Commit(ctx, func() error {
					if f.store.mu.TryLock() {
						f.store.mu.Unlock()
						close(entered)
						return errors.New("authority guard released before durable write")
					}
					close(entered)
					select {
					case <-proceed:
					case <-ctx.Done():
						return ctx.Err()
					}
					if scenario == "append fails" {
						return failure
					}
					written.Store(true)
					return nil
				})
			}()
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			go func() {
				close(revoking)
				revoked <- f.store.Revoke(f.operator, issued.Client.ID)
			}()
			<-revoking
			close(proceed)
			var commitErr, revokeErr error
			select {
			case commitErr = <-committed:
			case <-ctx.Done():
				t.Fatal("commit guard did not release", ctx.Err())
			}
			select {
			case revokeErr = <-revoked:
			case <-ctx.Done():
				t.Fatal("revocation did not finish after the guard", ctx.Err())
			}
			if revokeErr != nil || scenario == "commit first" && (commitErr != nil || !written.Load()) ||
				scenario == "append fails" && (!errors.Is(commitErr, failure) || written.Load()) {
				t.Fatalf("authority ordering or append failure changed: commit=%v revoke=%v written=%v",
					commitErr, revokeErr, written.Load())
			}
		})
	}
}
