package conn

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"net"
	"path/filepath"
	"testing"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
)

func TestAttendedScreenDecidesOnlyAfterPairing(t *testing.T) {
	for _, paired := range []bool{false, true} {
		name := "unpaired"
		if paired {
			name = "paired"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			dials := make(chan net.Conn, 2)
			cfg := Config{Workspace: t.TempDir(), Socket: filepath.Join(t.TempDir(), "rpc"), Pairing: true, Dial: func(context.Context, string, string) (net.Conn, error) {
				select {
				case c := <-dials:
					return c, nil
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}}
			task, a := net.Pipe()
			defer a.Close()
			dials <- task
			accounts, b := net.Pipe()
			defer b.Close()
			defer accounts.Close()
			dials <- accounts
			end, _ := ctx.Deadline()
			a.SetDeadline(end)
			b.SetDeadline(end)
			const secret = "private-fixture-management"
			if paired {
				cfg.DecisionFile = credential(t, cfg.Socket, secret)
			}
			taskFile := credential(t, cfg.Socket, "private-fixture-task")
			open := make(chan opening, 1)
			go func() { c, err := Open(ctx, cfg, taskFile, p.AttachParams{}); open <- opening{c, err} }()
			e, m := peer{a, bufio.NewReader(a)}, peer{b, bufio.NewReader(b)}
			e.initialize(t, "boot")
			if paired {
				msg := e.read(t)
				if msg.Method != "approval/pair" || bytes.Contains(msg.Params, []byte(secret)) {
					t.Fatal(msg.Method)
				}
				e.send(t, p.Message{ID: msg.ID, Result: raw(t, p.ApprovalPairResult{Workspace: cfg.Workspace, Challenge: "fresh"})})
				msg = m.read(t)
				h := unmarshal[p.InitializeParams](t, msg.Params)
				if bytes.Contains(msg.Params, []byte(secret)) || h.Credential != p.PairingResponse("fresh", cfg.Workspace, secret) {
					t.Fatal("invalid management proof")
				}
				m.send(t, p.Message{ID: msg.ID, Result: raw(t, p.InitializeResult{Protocol: p.Version, Incarnation: "boot", Features: p.Features})})
			}
			msg := e.read(t)
			if msg.Method != "session/attach" {
				t.Fatal(msg.Method)
			}
			e.send(t, p.Message{ID: msg.ID, Result: raw(t, p.AttachResult{Mode: p.AttachSnapshot, Snapshot: &p.Snapshot{}, Incarnation: "boot"})})
			client := take(t, ctx, open)
			if client.err != nil {
				t.Fatal(client.err)
			}
			defer client.c.Close()
			for _, id := range []string{"effect-first", "effect-next"} {
				q := p.ApprovalDecideParams{ID: id, Revision: 1, SHA256: "digest", Decision: p.DecisionApprove, RequestKey: id}
				done := make(chan error, 1)
				go func() { _, err := client.c.DecideApproval(ctx, q); done <- err }()
				if !paired {
					if !errors.Is(take(t, ctx, done), ErrPairingRequired) {
						t.Fatal("unpaired decision")
					}
					continue
				}
				msg = m.read(t)
				if msg.Method != "approval/decideProtected" || unmarshal[p.ApprovalDecideParams](t, msg.Params) != q {
					t.Fatal(msg.Method)
				}
				m.send(t, p.Message{ID: msg.ID, Result: raw(t, p.ApprovalResult{Approval: p.Approval{ID: id, Decision: &q.Decision}})})
				if err := take(t, ctx, done); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
