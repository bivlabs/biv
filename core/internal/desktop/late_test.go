package desktop

import (
	"errors"
	"io"
	"testing"
)

func TestLateProgramIsClosedWithoutAWait(t *testing.T) {
	for _, tc := range []string{"no_wait", "wait_stopped"} {
		t.Run(tc, func(t *testing.T) {
			ctx, dir, l := session(t)
			stop := func() {}
			if tc == "wait_stopped" {
				_, stop = l.Await()
			}
			_, r := waitHello(t, ctx, dir, Hello{Permissions: waitGrants})
			stop()
			if _, err := r.ReadByte(); !errors.Is(err, io.EOF) {
				t.Fatalf("a program no wait took was kept: %v", err)
			}
			if l.Current() != nil {
				t.Fatal("a program no wait took is current")
			}
		})
	}
}
