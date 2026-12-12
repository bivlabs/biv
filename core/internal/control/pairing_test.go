package control

import (
	"context"
	"errors"
	"testing"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
)

func TestPermitRechecksPairAtCommit(t *testing.T) {
	for _, change := range []string{"subject", "workspace", "task-revoked", "manager-revoked", "disconnect"} {
		t.Run(change, func(t *testing.T) {
			f := setup(t)
			keys, err := f.store.SetupClient(f.operator, "fixture")
			if err != nil {
				t.Fatal(err)
			}
			task, err := f.store.Authenticate(keys.Task.Token)
			if err != nil {
				t.Fatal(err)
			}
			s := EffectSubject{Task: keys.Task.Client.ID, Workspace: f.workspace, Run: "run", ID: "effect-one", Sequence: 5, Digest: "digest", Decision: "approve", Deadline: time.Now().Add(time.Hour)}
			b, id, err := task.BeginPairing(t.Context(), f.workspace, s)
			if err != nil {
				t.Fatal(err)
			}
			life, stop := context.WithCancel(t.Context())
			defer stop()
			who, _, err := f.store.AuthenticateDecision(life, p.PairingResponse(id, f.workspace, keys.Management.Token))
			if err != nil {
				t.Fatal(err)
			}
			permit, err := b.Bind(who, s)
			if err != nil {
				t.Fatal(err)
			}
			switch change {
			case "subject":
				s.Task = keys.Management.Client.ID
			case "workspace":
				s.Workspace = t.TempDir()
			case "task-revoked":
				err = f.store.Revoke(f.operator, keys.Task.Client.ID)
			case "manager-revoked":
				err = f.store.Revoke(f.operator, keys.Management.Client.ID)
			case "disconnect":
				stop()
			}
			if err != nil {
				t.Fatal(err)
			}
			wrote := false
			err = permit.Commit(t.Context(), s, func() error { wrote = true; return nil })
			if !errors.Is(err, ErrForbidden) || wrote {
				t.Fatalf("commit=%t err=%v", wrote, err)
			}
		})
	}
}
