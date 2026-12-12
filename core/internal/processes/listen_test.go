package processes

import (
	"errors"
	"net"
	"strings"
	"syscall"
	"testing"
)

func TestPortHolderNamesTheProcessGroupThatListens(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	group := syscall.Getpgrp()
	owned := Record{ID: "server", State: Running, PID: group}
	holder, err := PortHolder(t.Context(), port, []Record{{ID: "other", State: Running, PID: group + 1_000_000}, owned})
	if err != nil || holder.ID != "server" {
		t.Fatalf("holder %+v: %v", holder, err)
	}
	if _, err := PortHolder(t.Context(), port, []Record{{ID: "ended", State: Completed, PID: group}}); !errors.Is(err, ErrNotOwned) {
		t.Fatalf("an ended process held the port: %v", err)
	}
	if _, err := PortHolder(t.Context(), port, nil); !errors.Is(err, ErrNotOwned) {
		t.Fatalf("a port nobody here started was accepted: %v", err)
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := PortHolder(t.Context(), port, []Record{owned}); err == nil || !strings.Contains(err.Error(), "nothing is listening") {
		t.Fatalf("a closed port was held: %v", err)
	}
	if _, err := PortHolder(t.Context(), 0, []Record{owned}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("port 0 was checked: %v", err)
	}
}
