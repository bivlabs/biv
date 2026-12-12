package protocolbench

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
)

type httpSide struct {
	log    *journal
	runs   []core.Run
	client *http.Client
	peak   bounds
}

func newHTTP(t testing.TB, n int) *httpSide {
	l := listen(t)
	path := l.Addr().String()
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx, path) }}
	h := &httpSide{log: newJournal(t), client: &http.Client{Transport: tr, Timeout: 150 * time.Second}}
	for i := range n {
		h.runs = append(h.runs, pastRun(i))
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/runs/{id}/events", h.events)
	mux.HandleFunc("GET /v1/runs", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(h.runs)
	})
	server := &http.Server{Handler: mux}
	done := make(chan struct{})
	go func() { defer close(done); server.Serve(l) }()
	t.Cleanup(func() { tr.CloseIdleConnections(); server.Shutdown(t.Context()); server.Close(); <-done })
	return h
}
func (h *httpSide) publish(at time.Time, text string, must bool) { h.log.commit(at, text, must) }
func (h *httpSide) batch(after uint64) ([]core.Event, uint64, <-chan struct{}, error) {
	j := h.log
	j.mu.Lock()
	defer j.mu.Unlock()
	total := uint64(len(j.ends) - 1)
	if after > total {
		return nil, 0, nil, fmt.Errorf("cursor %d exceeds %d", after, total)
	}
	var events []core.Event
	size := 0
	for i := after; i < total && i < after+128; i++ {
		n := int(j.ends[i+1] - j.ends[i] - 1)
		if size+n > 1<<20 && len(events) > 0 {
			break
		}
		data := make([]byte, n)
		if _, err := j.file.ReadAt(data, j.ends[i]); err != nil {
			return nil, 0, nil, err
		}
		var e core.Event
		if err := json.Unmarshal(data, &e); err != nil {
			return nil, 0, nil, err
		}
		if e.Sequence != i+1 {
			return nil, 0, nil, fmt.Errorf("invalid journal sequence %d", e.Sequence)
		}
		events = append(events, e)
		size += len(data)
	}
	h.peak.entries = max(h.peak.entries, len(events))
	h.peak.payload = max(h.peak.payload, size)
	return events, total, j.changed, nil
}
func (h *httpSide) events(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("id") != runID {
		http.NotFound(w, r)
		return
	}
	var after uint64
	if s := r.URL.Query().Get("after"); s != "" {
		var err error
		after, err = strconv.ParseUint(s, 10, 64)
		if err != nil {
			http.Error(w, "invalid cursor", 400)
			return
		}
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	enc := json.NewEncoder(w)
	controller := http.NewResponseController(w)
	for {
		b, total, changed, err := h.batch(after)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		for _, e := range b {
			if enc.Encode(e) != nil {
				return
			}
			after = e.Sequence
		}
		if controller.Flush() != nil {
			return
		}
		if after == total {
			select {
			case <-changed:
			case <-r.Context().Done():
				return
			}
		} else if r.Context().Err() != nil {
			return
		}
	}
}
func (h *httpSide) open(after *uint64) (*screen, error) {
	var cursor uint64
	if after != nil {
		cursor = *after
	}
	resp, err := h.client.Get(fmt.Sprintf("http://unix/v1/runs/%s/events?after=%d", runID, cursor))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		return nil, fmt.Errorf("events: %s", resp.Status)
	}
	dec := json.NewDecoder(resp.Body)
	return &screen{close: func() { resp.Body.Close() }, next: func() (change, error) {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return change{}, err
		}
		var id struct {
			Sequence uint64
			RunID    string `json:"run_id"`
			Kind     string
		}
		if err := json.Unmarshal(raw, &id); err != nil {
			return change{}, err
		}
		if id.RunID != runID {
			return change{}, fmt.Errorf("unexpected run %q", id.RunID)
		}
		var payload struct {
			Text    string
			Time    time.Time
			Message struct{ Content string }
		}
		if err := json.Unmarshal(raw, &payload); err != nil {
			return change{}, err
		}
		switch id.Kind {
		case "text_delta":
		case "message":
			payload.Text = payload.Message.Content
		default:
			return change{}, fmt.Errorf("unexpected event %q", id.Kind)
		}
		return change{seq: id.Sequence, at: payload.Time, text: payload.Text, item: itemID}, nil
	}}, nil
}
func (h *httpSide) history() (int, int, error) {
	resp, err := h.client.Get("http://unix/v1/runs")
	if err != nil {
		return 0, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, 0, err
	}
	var list []core.Run
	if err := json.Unmarshal(body, &list); err != nil {
		return 0, 0, err
	}
	n := 0
	for _, r := range list {
		if r.SessionID == threadID && r.Request.Workspace == "/workspace" {
			n++
		}
	}
	return n, len(body), nil
}
func (h *httpSide) stats() bounds {
	h.log.mu.Lock()
	defer h.log.mu.Unlock()
	b := h.peak
	b.ring = len(h.log.ends) - 1
	return b
}
