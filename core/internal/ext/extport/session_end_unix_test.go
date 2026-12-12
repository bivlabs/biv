//go:build unix

package extport

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/ext/hooks"
	"github.com/bivlabs/biv/core/protocol"
)

func TestSessionEndSharesOneBudgetAcrossParallelHeads(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"handshake", "blocked"} {
		if err := syscall.Mkfifo(filepath.Join(dir, name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	notices := make(chan string, 3)
	head := func(id string, commands ...string) *RunHooks {
		var set []hooks.Hook
		for _, command := range commands {
			set = append(set, hooks.Hook{Event: hooks.SessionEnd, Origin: hooks.User, Command: command, Timeout: 20 * time.Second})
		}
		return BindHooks(set, Scope{Thread: id, Workspace: dir, Notice: func(_ protocol.ExtensionNotice, text string) error {
			notices <- text
			return nil
		}}, nil, false)
	}
	reader := head("reader", `read -r token < handshake && printf '%s' "$token" > receipt`, `read -r token < blocked`)
	writer := head("writer", `printf 'delivered\n' > handshake`)
	done := make(chan struct{})
	go func() {
		defer close(done)
		EndSessions(context.Background(), []*RunHooks{reader, writer}, "shutdown")
	}()
	select {
	case <-done:
	case <-time.After(12 * time.Second):
		<-done
		t.Fatal("shutdown waited for an individual 20-second timeout")
	}
	got, err := os.ReadFile(filepath.Join(dir, "receipt"))
	if err != nil || string(got) != "delivered" {
		t.Fatalf("heads did not rendezvous before deadline: %q, %v", got, err)
	}
	if len(notices) != 1 || !strings.Contains(<-notices, "deadline exceeded") {
		t.Fatal("blocked command did not report its deadline")
	}
}
