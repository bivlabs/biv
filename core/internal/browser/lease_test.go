package browser

import (
	"context"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core/admission"
)

func TestLeasePrioritizesInteractiveWorkAndReleasesOnce(t *testing.T) {
	m := NewWithAdmission(t.Context(), t.TempDir(), admission.New(admission.Limits{
		Total: 1, PerWorkspace: 1, QueueTotal: 8, QueuePerWorkspace: 8,
	}))
	defer m.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	release, err := m.pool.Acquire(ctx, admission.Owner{RequestID: "first"})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	background := make(chan func(), 1)
	interactive := make(chan func(), 1)
	for i, output := range []chan func(){background, interactive} {
		go func() {
			release, err := m.pool.Acquire(ctx, admission.Owner{Interactive: i == 1})
			if err != nil {
				output <- nil
				return
			}
			output <- release
			<-ctx.Done()
			release()
		}()
		for {
			snapshot, changed := m.Scheduling("")
			if len(snapshot.Waiting) == i+1 {
				break
			}
			select {
			case <-changed:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
	}
	release()
	release()
	select {
	case done := <-interactive:
		if done == nil {
			t.Fatal("interactive admission failed")
		}
		defer done()
		select {
		case <-background:
			t.Fatal("background request bypassed the interactive lease")
		default:
		}
		done()
	case <-ctx.Done():
		t.Fatal("interactive request did not receive the lease")
	}
	select {
	case done := <-background:
		if done == nil {
			t.Fatal("background admission failed")
		}
		done()
	case <-ctx.Done():
		t.Fatal("background request did not resume")
	}
	snapshot, _ := m.Scheduling("")
	if len(snapshot.Active) != 0 || len(snapshot.Waiting) != 0 {
		t.Fatal("lease remained owned")
	}
}

func TestProfileLockExcludesAnotherOwner(t *testing.T) {
	directory := t.TempDir()
	release, err := lockProfile(directory)
	if err != nil {
		t.Fatal(err)
	}
	if extra, err := lockProfile(directory); err == nil {
		_ = extra()
		t.Fatal("same profile obtained two owners")
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	next, err := lockProfile(directory)
	if err != nil {
		t.Fatal(err)
	}
	if err := next(); err != nil {
		t.Fatal(err)
	}
}
