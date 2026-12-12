package conn

import (
	"bufio"
	"context"
	"net"
	"path/filepath"
	"testing"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
)

func TestForkDeclaresAttendanceLikeStart(t *testing.T) {
	for _, tc := range []struct {
		name        string
		pairing     bool
		given, want p.Attendance
	}{
		{"paired", true, "", p.Attended},
		{"chosen", true, p.Unattended, p.Unattended},
		{"unpaired", false, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			dials := make(chan net.Conn, 1)
			cfg := Config{Workspace: t.TempDir(), Socket: filepath.Join(t.TempDir(), "rpc"), Pairing: tc.pairing, Dial: func(context.Context, string, string) (net.Conn, error) {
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
			end, _ := ctx.Deadline()
			a.SetDeadline(end)
			taskFile := credential(t, cfg.Socket, "private-fixture-task")
			open := make(chan opening, 1)
			go func() { c, err := Open(ctx, cfg, taskFile, p.AttachParams{}); open <- opening{c, err} }()
			e := peer{a, bufio.NewReader(a)}
			e.initialize(t, "boot")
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
			q := p.ThreadForkParams{RequestKey: "pick", Thread: "source", AfterTurn: "t1", Attendance: tc.given}
			done := make(chan error, 1)
			go func() { _, err := client.c.ForkThread(ctx, q); done <- err }()
			msg = e.read(t)
			q.Attendance = tc.want
			if msg.Method != "thread/fork" || unmarshal[p.ThreadForkParams](t, msg.Params) != q {
				t.Fatalf("%s %s", msg.Method, msg.Params)
			}
			e.send(t, p.Message{ID: msg.ID, Result: raw(t, p.ThreadResult{Thread: p.Thread{ID: "fork"}})})
			if err := take(t, ctx, done); err != nil {
				t.Fatal(err)
			}
		})
	}
}
