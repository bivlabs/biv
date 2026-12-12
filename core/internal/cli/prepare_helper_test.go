package cli_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/cli"
	"github.com/bivlabs/biv/core/internal/client"
	"github.com/bivlabs/biv/core/internal/control"
)

func TestMain(m *testing.M) {
	if os.Getenv("BIV_CORE_TEST_CLI_PROCESS") != "1" {
		os.Exit(m.Run())
	}
	var observer net.Conn
	if len(os.Args) > 3 && os.Args[3] == "serve" {
		conn, err := net.DialTimeout("tcp", os.Getenv("BIV_CORE_TEST_BOOTSTRAP_OBSERVER"), 5*time.Second)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		observer = conn
		if err := observer.SetDeadline(time.Now().Add(30 * time.Second)); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		err = json.NewEncoder(observer).Encode(struct {
			PID       int    `json:"pid"`
			Directory string `json:"directory"`
		}{os.Getpid(), os.Args[2]})
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		var release struct {
			Continue bool `json:"continue"`
		}
		if err := json.NewDecoder(observer).Decode(&release); err != nil || !release.Continue {
			fmt.Fprintln(os.Stderr, "fixture startup gate was not released", err)
			os.Exit(1)
		}
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := cli.Run(ctx, os.Args[1:], cli.Streams{In: os.Stdin, Out: os.Stdout, Err: os.Stderr})
	cancel()
	if observer != nil {
		message := ""
		if err != nil {
			message = err.Error()
		}
		err = errors.Join(err, json.NewEncoder(observer).Encode(struct {
			Error string `json:"error"`
		}{message}), observer.Close())
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

type preparationPeer struct {
	pid       int
	directory string
	conn      net.Conn
	released  sync.Once
	stopped   sync.Once
	done      chan error
}

func (p *preparationPeer) allow(t *testing.T) {
	t.Helper()
	p.released.Do(func() {
		if err := json.NewEncoder(p.conn).Encode(struct {
			Continue bool `json:"continue"`
		}{true}); err != nil {
			t.Errorf("release fixture startup: %v", err)
		}
	})
}

func (p *preparationPeer) stop(t *testing.T) {
	t.Helper()
	p.stopped.Do(func() {
		p.allow(t)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		token, err := control.ReadOperatorToken(filepath.Join(p.directory, "control"))
		if err == nil {
			err = client.NewWithToken(filepath.Join(p.directory, "core.sock"), token).Call(ctx, http.MethodPost, "/v1/shutdown", nil, nil)
		}
		if err != nil {
			t.Errorf("stop owned fixture runtime: %v", err)
			if process, findErr := os.FindProcess(p.pid); findErr == nil {
				if killErr := process.Kill(); killErr != nil && !errors.Is(killErr, os.ErrProcessDone) {
					t.Errorf("clean up fixture runtime: %v", killErr)
				}
			}
		}
		select {
		case err := <-p.done:
			if err != nil {
				t.Errorf("fixture runtime shutdown: %v", err)
			}
		case <-ctx.Done():
			t.Error("owned fixture runtime did not finish")
			if process, err := os.FindProcess(p.pid); err == nil {
				if err := process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
					t.Errorf("clean up unfinished fixture: %v", err)
				}
			}
		}
	})
}

type preparationObserver struct {
	address string
	entered chan *preparationPeer
	starts  atomic.Int32
}

func observePreparation(t *testing.T, release bool) *preparationObserver {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	observer := &preparationObserver{address: listener.Addr().String(), entered: make(chan *preparationPeer, 16)}
	var mu sync.Mutex
	var peers []*preparationPeer
	var workers sync.WaitGroup
	acceptDone := make(chan struct{})
	go func() {
		defer close(acceptDone)
		for {
			conn, err := listener.Accept()
			if err != nil {
				if !errors.Is(err, net.ErrClosed) {
					t.Errorf("fixture observer accept: %v", err)
				}
				return
			}
			workers.Add(1)
			go func() {
				defer workers.Done()
				decoder := json.NewDecoder(conn)
				var start struct {
					PID       int    `json:"pid"`
					Directory string `json:"directory"`
				}
				if err := decoder.Decode(&start); err != nil {
					t.Error(err)
					if err := conn.Close(); err != nil {
						t.Error(err)
					}
					return
				}
				peer := &preparationPeer{pid: start.PID, directory: start.Directory, conn: conn, done: make(chan error, 1)}
				mu.Lock()
				peers = append(peers, peer)
				mu.Unlock()
				observer.starts.Add(1)
				observer.entered <- peer
				if release {
					peer.allow(t)
				}
				var end struct {
					Error string `json:"error"`
				}
				err = decoder.Decode(&end)
				if end.Error != "" {
					err = errors.Join(err, errors.New(end.Error))
				}
				peer.done <- errors.Join(err, conn.Close())
			}()
		}
	}()
	t.Cleanup(func() {
		if err := listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			t.Error(err)
		}
		<-acceptDone
		mu.Lock()
		all := append([]*preparationPeer(nil), peers...)
		mu.Unlock()
		for _, peer := range all {
			peer.stop(t)
		}
		workers.Wait()
	})
	return observer
}
