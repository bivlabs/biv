package screen

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/conn"
)

func detailPeer(t *testing.T, blobs map[p.BlobRef]string) (*conn.Client, <-chan p.Message) {
	t.Helper()
	return detailPeerWithTimes(t, blobs, nil, false)
}

func detailPeerWithTimes(t *testing.T, blobs map[p.BlobRef]string, times func(p.ItemTimesParams) (p.ItemTimesResult, *p.Error), paired bool) (*conn.Client, <-chan p.Message) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	a, b := net.Pipe()
	cfg := conn.Config{Socket: "fixture", Pairing: paired, Dial: func(context.Context, string, string) (net.Conn, error) { return a, nil }}
	capability := filepath.Join(t.TempDir(), "capability.json")
	if err := os.WriteFile(capability, []byte(`{"version":1,"socket":"fixture","token":"test"}`), 0600); err != nil {
		t.Fatal(err)
	}
	calls := make(chan p.Message, 32)
	done := make(chan struct{})
	go func() {
		defer close(done)
		reader := bufio.NewReader(b)
		for {
			line, err := reader.ReadBytes('\n')
			if err != nil {
				return
			}
			m, fault := p.Decode(line)
			if fault != nil {
				t.Error(fault)
				return
			}
			reply := p.Message{ID: m.ID}
			var result any
			switch m.Method {
			case "session/initialize":
				result = p.InitializeResult{Protocol: conn.Version, Incarnation: "test", Features: p.Features}
			case "session/attach":
				result = p.AttachResult{Mode: p.AttachSnapshot, Incarnation: "test", Snapshot: &p.Snapshot{}}
			case p.ItemTimesMethod:
				calls <- m
				var q p.ItemTimesParams
				if err := json.Unmarshal(m.Params, &q); err != nil {
					t.Error(err)
					return
				}
				if times == nil {
					reply.Error = &p.Error{Code: p.CodeMethodNotFound, Message: "not registered"}
				} else {
					result, reply.Error = times(q)
				}
			case "blob/read":
				calls <- m
				var req p.BlobReadParams
				if err := json.Unmarshal(m.Params, &req); err != nil {
					t.Error(err)
					return
				}
				data, ok := blobs[req.Blob]
				if !ok || req.Offset < 0 || req.Offset > int64(len(data)) {
					reply.Error = &p.Error{Code: p.CodeInvalidParams, Message: "private wire diagnostic"}
					break
				}
				end := len(data)
				if req.Offset == 0 && end > 1 {
					end /= 2
				}
				result = p.BlobReadResult{Size: int64(len(data)), Data: []byte(data[req.Offset:end]), EOF: end == len(data)}
			case "preview/open", "turn/steer", "turn/start":
				calls <- m
				result = p.Empty{}
			default:
				t.Errorf("unexpected method: %s", m.Method)
				return
			}
			if reply.Error == nil {
				reply.Result, err = json.Marshal(result)
				if err != nil {
					t.Error(err)
					return
				}
			}
			line, err = p.Encode(reply)
			if err != nil {
				t.Error(err)
				return
			}
			if _, err = b.Write(line); err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() { cancel(); a.Close(); b.Close(); <-done })
	c, err := conn.Open(ctx, cfg, capability, p.AttachParams{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c, calls
}
