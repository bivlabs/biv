package supervise_test

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/desktop"
	"github.com/bivlabs/biv/core/internal/desktop/supervise"
)

var lateGrants = desktop.Hello{Permissions: desktop.Permissions{Accessibility: true, ScreenRecording: true},
	Hosts: []desktop.App{{BundleID: "example.term", Name: "Term"}}}

func TestLateProgramIsNotKept(t *testing.T) {
	for _, tc := range []string{"timed_out", "stopped"} {
		t.Run(tc, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			dir := shortDir(t)
			s, err := supervise.Listen(dir)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := s.Close(); err != nil {
					t.Error(err)
				}
			})
			ctl, w := newWaitTurn(t, s, dir)
			if st := w.state(t, ctx); st != (desktop.State{}) {
				t.Fatal(st)
			}

			turn := w.turn(ctl, s, dir, "late")
			switch tc {
			case "timed_out":
				supervise.SetWait(s, 0)
				if _, err := turn.Client(ctx, false); !errors.Is(err, desktop.ErrUnavailable) {
					t.Fatal(err)
				}
			case "stopped":
				stopped, stop := context.WithCancel(ctx)
				result := make(chan error, 1)
				go func() { _, err := turn.Client(stopped, false); result <- err }()
				if st := w.state(t, ctx); st.Wanted != "late" {
					t.Fatal(st)
				}
				stop()
				if err := <-result; !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			}
			if err := turn.End(ctx); err != nil {
				t.Fatal(err)
			}
			if tc == "timed_out" {
				if st := w.state(t, ctx); st.Wanted != "late" {
					t.Fatal(st)
				}
			}
			if st := w.state(t, ctx); st != (desktop.State{}) {
				t.Fatal(st)
			}

			late := lateHello(t, ctx, dir)
			if _, err := late.ReadByte(); !errors.Is(err, io.EOF) {
				t.Fatalf("a late program was kept: %v", err)
			}

			supervise.SetWait(s, time.Minute)
			next := w.turn(ctl, s, dir, "next")
			got := make(chan error, 1)
			go func() { _, err := next.Client(ctx, false); got <- err }()
			if st := w.state(t, ctx); st.Wanted != "next" {
				t.Fatal("the next turn did not wait for its own program", st)
			}
			serveProgram(t, ctx, dir, lateGrants)
			if err := <-got; err != nil {
				t.Fatal(err)
			}
			if err := next.End(ctx); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func lateHello(t *testing.T, ctx context.Context, dir string) *bufio.Reader {
	t.Helper()
	conn, err := new(net.Dialer).DialContext(ctx, "unix", filepath.Join(dir, "helper", "helper.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	d, _ := ctx.Deadline()
	if err := conn.SetDeadline(d); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write(helloLine(t, dir, lateGrants)); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(conn)
	if _, err := r.ReadBytes('\n'); err != nil {
		t.Fatal("hello not acknowledged", err)
	}
	return r
}
