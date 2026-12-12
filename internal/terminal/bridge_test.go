package terminal

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/protocol"
)

type fixturePeer struct {
	mu       sync.Mutex
	inputs   []protocol.ProcessInput
	sizes    []protocol.ProcessResize
	writeErr error
	record   protocol.Process
	events   func(context.Context, func(protocol.ProcessEvent) error) (uint64, error)
}

func (f *fixturePeer) Process(context.Context, string) (protocol.Process, error) {
	return f.record, nil
}
func (f *fixturePeer) ProcessEvents(ctx context.Context, _ string, after uint64, consume func(protocol.ProcessEvent) error) (uint64, error) {
	if after != 0 {
		return after, errors.New("a fresh terminal must reconstruct from zero")
	}
	return f.events(ctx, consume)
}
func (f *fixturePeer) WriteProcess(_ context.Context, _ string, request protocol.ProcessInput) (protocol.ProcessReceipt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inputs = append(f.inputs, request)
	return protocol.ProcessReceipt{}, f.writeErr
}
func (f *fixturePeer) ResizeProcess(_ context.Context, _ string, request protocol.ProcessResize) (protocol.ProcessReceipt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sizes = append(f.sizes, request)
	return protocol.ProcessReceipt{}, nil
}

func bridgeContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestBridgeDetachSendsOnlyPrecedingBytesAndClosesItsReader(t *testing.T) {
	ready := make(chan struct{})
	peer := &fixturePeer{events: func(ctx context.Context, _ func(protocol.ProcessEvent) error) (uint64, error) {
		close(ready)
		<-ctx.Done()
		return 0, ctx.Err()
	}}
	ctx := bridgeContext(t)
	bridge := New(ctx, peer, "P1")
	bridge.out = io.Discard
	reader, writer := io.Pipe()
	t.Cleanup(func() { _ = writer.Close() })
	done := make(chan error, 1)
	go func() { done <- bridge.forward(ctx, reader, func() (int, int, error) { return 80, 24, nil }) }()
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal("event observation did not start")
	}
	if _, err := writer.Write([]byte("typed\x1dnever-forward-this")); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, ErrDetached) {
			t.Fatalf("detach: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("detaching left the input/event workers alive")
	}
	if len(peer.inputs) != 1 || string(peer.inputs[0].Data) != "typed" ||
		peer.inputs[0].RequestID == "" || peer.inputs[0].EOF || bridge.PendingInput != nil ||
		len(peer.sizes) != 1 || peer.sizes[0].Cols != 80 || peer.sizes[0].Rows != 24 {
		t.Fatalf("unexpected input/resize: %+v %+v", peer.inputs, peer.sizes)
	}
	if _, err := writer.Write([]byte("after")); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("owned input reader remained open: %v", err)
	}
}

func TestBridgePreservesRawOutputAndStopsOnRetentionLoss(t *testing.T) {
	for _, truncated := range []bool{false, true} {
		t.Run(map[bool]string{false: "complete", true: "truncated"}[truncated], func(t *testing.T) {
			code := 0
			peer := &fixturePeer{record: protocol.Process{ID: "P1", State: protocol.Completed, ExitCode: &code}}
			raw := []byte{0xff, 0, 0x1b, '[', '2', 'J'}
			peer.events = func(_ context.Context, consume func(protocol.ProcessEvent) error) (uint64, error) {
				if err := consume(protocol.ProcessEvent{ProcessID: "P1", Sequence: 1, Kind: "output", Data: raw}); err != nil {
					return 0, err
				}
				if truncated {
					if err := consume(protocol.ProcessEvent{ProcessID: "P1", Sequence: 2, Kind: "output_truncated"}); err != nil {
						return 1, err
					}
				}
				return 1, nil
			}
			ctx := bridgeContext(t)
			bridge := New(ctx, peer, "P1")
			var output bytes.Buffer
			bridge.out = &output
			reader, writer := io.Pipe()
			defer writer.Close()
			err := bridge.forward(ctx, reader, func() (int, int, error) { return 80, 24, nil })
			if truncated && !errors.Is(err, ErrTruncated) || !truncated && err != nil ||
				!bytes.Equal(output.Bytes(), raw) || bridge.Cursor != 1 {
				t.Fatalf("raw output/cursor: %x cursor=%d err=%v", output.Bytes(), bridge.Cursor, err)
			}
		})
	}
}

func TestBridgeKeepsAnUncertainInputWithoutResendingIt(t *testing.T) {
	ready := make(chan struct{})
	failure := errors.New("connection lost after write")
	peer := &fixturePeer{writeErr: failure, events: func(ctx context.Context, _ func(protocol.ProcessEvent) error) (uint64, error) {
		close(ready)
		<-ctx.Done()
		return 0, ctx.Err()
	}}
	ctx := bridgeContext(t)
	bridge := New(ctx, peer, "P1")
	bridge.out = io.Discard
	reader, writer := io.Pipe()
	defer writer.Close()
	done := make(chan error, 1)
	go func() { done <- bridge.forward(ctx, reader, func() (int, int, error) { return 80, 24, nil }) }()
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal("observer did not start")
	}
	if _, err := writer.Write([]byte("input")); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, failure) {
			t.Fatalf("uncertain input error lost: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("uncertain input left a worker alive")
	}
	if len(peer.inputs) != 1 || bridge.PendingInput == nil ||
		bridge.PendingInput.RequestID != peer.inputs[0].RequestID || string(bridge.PendingInput.Data) != "input" {
		t.Fatalf("input was retried or forgotten: %+v %+v", peer.inputs, bridge.PendingInput)
	}
}
