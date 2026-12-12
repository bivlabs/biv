package browser

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func TestPipePeer(t *testing.T) {
	if len(os.Args) == 0 || os.Args[len(os.Args)-1] != "cdp-peer" {
		return
	}
	input := bufio.NewReader(os.NewFile(3, "cdp-input"))
	output := os.NewFile(4, "cdp-output")
	for {
		raw, err := input.ReadBytes(0)
		if err != nil {
			os.Exit(0)
		}
		var request packet
		if json.Unmarshal(raw[:len(raw)-1], &request) != nil {
			os.Exit(2)
		}
		if request.Method == "hold" {
			continue
		}
		if request.Method == "Browser.close" {
			os.Exit(0)
		}
		event, _ := json.Marshal(packet{SessionID: request.SessionID, Method: "Page.ready", Params: json.RawMessage(`{"ok":true}`)})
		reply, _ := json.Marshal(packet{ID: request.ID, Result: json.RawMessage(`{"value":"reply"}`)})
		if request.Method == "sized" {
			var size int
			if err := json.Unmarshal(request.Params, &size); err != nil || size < len(reply) {
				os.Exit(2)
			}
			reply = append(bytes.Repeat([]byte{' '}, size-len(reply)), reply...)
		}
		if request.Method == "malformed" {
			reply = []byte("{")
		}
		if _, err := output.Write(append(event, 0)); err != nil {
			os.Exit(3)
		}
		if _, err := output.Write(append(reply, 0)); err != nil {
			os.Exit(3)
		}
	}
}

func TestPipeIncomingFrameLimit(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	conn, err := startPipe(ctx, executable, []string{"-test.run=^TestPipePeer$", "--", "cdp-peer"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
	})
	const limit = 12 << 20
	var reply struct{ Value string }
	if err := conn.call(ctx, "", "sized", limit-1, &reply); err != nil || reply.Value != "reply" {
		t.Fatalf("frame one byte under limit: reply = %q, err = %v", reply.Value, err)
	}
	if err := conn.call(ctx, "", "sized", limit+1, &reply); !errors.Is(err, bufio.ErrTooLong) {
		t.Fatalf("frame one byte over limit: got %v, want scanner size error", err)
	}
}

func TestPipeSeparatesEventsRepliesAndCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	conn, err := startPipe(ctx, executable, []string{"-test.run=^TestPipePeer$", "--", "cdp-peer"})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var response struct{ Value string }
	if err := conn.call(ctx, "page", "read", map[string]string{"url": "https://example.com"}, &response); err != nil || response.Value != "reply" {
		t.Fatalf("reply lost: %+v, %v", response, err)
	}
	select {
	case event := <-conn.events:
		if event.Method != "Page.ready" || event.SessionID != "page" {
			t.Fatalf("event changed: %+v", event)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	cancelled, stop := context.WithCancel(ctx)
	stop()
	if err := conn.call(cancelled, "page", "hold", nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled call: %v", err)
	}
	if err := conn.call(ctx, "page", "read", nil, &response); err != nil {
		t.Fatalf("one cancelled call broke the pipe: %v", err)
	}
	if err := conn.call(ctx, "page", "malformed", nil, nil); err == nil || !strings.Contains(err.Error(), "invalid CDP packet") {
		t.Fatalf("malformed response accepted: %v", err)
	}
}
