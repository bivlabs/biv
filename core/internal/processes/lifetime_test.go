package processes_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core/admission"
	"github.com/bivlabs/biv/core/internal/processes"
)

type processPeer struct {
	conn    net.Conn
	decoder *json.Decoder
}

func TestProcessLifetimeHelper(t *testing.T) {
	if len(os.Args) < 3 || os.Args[len(os.Args)-2] != "process-lifetime-helper" {
		return
	}
	if err := runProcessPeer(os.Args[len(os.Args)-1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	os.Exit(0)
}

func runProcessPeer(address string) error {
	conn, err := net.DialTimeout("tcp", address, 5*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(30 * time.Second)); err != nil {
		return err
	}
	encoder, decoder := json.NewEncoder(conn), json.NewDecoder(conn)
	if err := encoder.Encode(os.Getpid()); err != nil {
		return err
	}
	for {
		var command string
		if err := decoder.Decode(&command); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		switch command {
		case "spawn":
			cmd := exec.Command(os.Args[0], "-test.run=^TestProcessLifetimeHelper$", "process-lifetime-helper", address)
			cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
			if err := cmd.Start(); err != nil {
				return err
			}
			go func() {
				if err := cmd.Wait(); err != nil {
					fmt.Fprintln(os.Stderr, err)
				}
			}()
		case "ping":
			if err := encoder.Encode(os.Getpid()); err != nil {
				return err
			}
		case "exit":
			return nil
		default:
			return fmt.Errorf("unknown process fixture command %q", command)
		}
	}
}

func processListener(t *testing.T) *net.TCPListener {
	t.Helper()
	listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	if err := listener.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return listener
}

func processRequest(t *testing.T, listener *net.TCPListener) processes.Start {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return processes.Start{RequestID: "start", Argv: []string{executable,
		"-test.run=^TestProcessLifetimeHelper$", "process-lifetime-helper", listener.Addr().String()}, Timeout: 20}
}

func acceptProcess(t *testing.T, listener *net.TCPListener) processPeer {
	t.Helper()
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	peer := processPeer{conn, json.NewDecoder(conn)}
	var pid int
	if err := peer.decoder.Decode(&pid); err != nil {
		t.Fatal(err)
	}
	return peer
}

func (peer processPeer) command(t *testing.T, command string) {
	t.Helper()
	if err := json.NewEncoder(peer.conn).Encode(command); err != nil {
		t.Fatal(err)
	}
}

func (peer processPeer) alive(t *testing.T) {
	t.Helper()
	peer.command(t, "ping")
	var pid int
	if err := peer.decoder.Decode(&pid); err != nil {
		t.Fatalf("independent workspace process stopped: %v", err)
	}
}

func TestLeaderExitCleansDescendantsAndPreservesOtherWorkspace(t *testing.T) {
	m := manager(t)
	otherListener := processListener(t)
	_, err := m.Start(t.Context(), processes.Owner{RunID: "other", Workspace: t.TempDir()}, processRequest(t, otherListener))
	if err != nil {
		t.Fatal(err)
	}
	other := acceptProcess(t, otherListener)
	listener := processListener(t)
	record, err := m.Start(t.Context(), processes.Owner{RunID: "leader", Workspace: t.TempDir()}, processRequest(t, listener))
	if err != nil {
		t.Fatal(err)
	}
	leader := acceptProcess(t, listener)
	leader.command(t, "spawn")
	descendant := acceptProcess(t, listener)
	leader.command(t, "exit")
	view := observe(t, m, record.ID, func(v processes.View) bool { return v.Process.State != processes.Running })
	if view.Process.State != processes.Completed {
		t.Errorf("leader exit did not finish successfully: %+v", view.Process)
	}
	var pid int
	if err := descendant.decoder.Decode(&pid); !errors.Is(err, io.EOF) {
		t.Errorf("owned descendant survived leader exit: %v", err)
	}
	other.alive(t)
}

func TestPipeLaunchFailurePreservesOriginalError(t *testing.T) {
	m, _ := admissionManager(t, admission.Limits{Total: 1, PerWorkspace: 1})
	workspace := t.TempDir()
	owner := processes.Owner{RunID: "missing", Workspace: workspace}
	_, err := m.Start(t.Context(), owner,
		processes.Start{RequestID: "missing", Argv: []string{filepath.Join(workspace, "missing")}, Timeout: 10})
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed pipe exec lost original error: %v", err)
	}
	if _, err := m.Start(t.Context(), owner, processes.Start{RequestID: "next", Argv: []string{"/bin/cat"}, Timeout: 10}); err != nil {
		t.Fatalf("failed launch retained its slot: %v", err)
	}
}
