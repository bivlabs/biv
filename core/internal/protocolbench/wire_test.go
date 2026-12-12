package protocolbench

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
)

type timedDelta struct {
	p.ItemDelta
	Sent int64 `json:"bench_ns"`
}
type timedItem struct {
	p.ItemChanged
	Sent int64 `json:"bench_ns"`
}

func frame(m p.Message, v any) ([]byte, error) {
	data, err := marshalParams(v)
	if err != nil {
		return nil, err
	}
	if m.Method == "" {
		m.Result = data
	} else {
		m.Params = data
	}
	return p.Encode(m)
}
func writeRPC(w io.Writer, m p.Message, v any) error {
	line, err := frame(m, v)
	if err != nil {
		return err
	}
	_, err = w.Write(line)
	return err
}
func reply(w io.Writer, id string, v any) error { return writeRPC(w, p.Message{ID: id}, v) }
func readRPC(r *bufio.Reader) (p.Message, int, error) {
	b, err := r.ReadBytes('\n')
	if err != nil {
		return p.Message{}, len(b), err
	}
	m, fault := p.Decode(b)
	if fault != nil {
		return m, len(b), fault
	}
	return m, len(b), nil
}
func sendChange(w io.Writer, e entry) error {
	h := p.Change{Seq: e.seq}
	if e.spec.Droppable {
		return writeRPC(w, p.Message{Method: e.spec.Name}, timedDelta{p.ItemDelta{Change: h, SeqFrom: e.from, Turn: runID, Item: e.item, Text: e.text}, e.at.UnixNano()})
	}
	return writeRPC(w, p.Message{Method: e.spec.Name}, timedItem{p.ItemChanged{Change: h, Item: p.Item{ID: e.item, Turn: runID, Kind: p.ItemMessage, Role: p.RoleBiv, State: p.ItemCompleted, Text: e.text, Display: p.Display{Title: "Answer"}}}, e.at.UnixNano()})
}
func attachRPC(c net.Conn, after *uint64) (*screen, error) {
	r := bufio.NewReader(c)
	call := func(id, method string, value, out any) (int, error) {
		if err := writeRPC(c, p.Message{ID: id, Method: method}, value); err != nil {
			return 0, err
		}
		m, n, err := readRPC(r)
		if err == nil && (m.ID != id || m.Kind() != p.KindResponse || m.Error != nil) {
			return n, fmt.Errorf("unexpected %s reply: %+v", method, m)
		}
		if err == nil {
			err = unmarshalParams(m.Result, out)
		}
		return n, err
	}
	var hello p.InitializeResult
	_, err := call("1", "session/initialize", p.InitializeParams{Protocol: p.Version, Client: p.ClientInfo{Name: "screen", Version: "bench"}, Features: p.Features}, &hello)
	if err != nil {
		return nil, err
	}
	var a p.AttachResult
	n, err := call("2", "session/attach", p.AttachParams{After: after}, &a)
	if err != nil {
		return nil, err
	}
	if a.Mode == p.AttachSnapshot && (a.Snapshot == nil || len(a.Snapshot.Threads) != 1) || a.Mode == p.AttachReplay && (after == nil || a.From != *after) {
		return nil, fmt.Errorf("invalid attach %+v", a)
	}
	return &screen{snapshot: a.Snapshot, seq: a.Seq, bytes: n, close: func() { c.Close() }, next: func() (change, error) {
		m, _, err := readRPC(r)
		if err != nil {
			return change{}, err
		}
		switch m.Method {
		case deltaSpec.Name:
			var d timedDelta
			err = unmarshalParams(m.Params, &d)
			return change{seq: d.Seq, from: d.SeqFrom, at: time.Unix(0, d.Sent), text: d.Text, item: d.Item}, err
		case completeSpec.Name:
			var i timedItem
			err = unmarshalParams(m.Params, &i)
			return change{seq: i.Seq, at: time.Unix(0, i.Sent), text: i.Item.Text, item: i.Item.ID}, err
		default:
			return change{}, fmt.Errorf("unexpected notification %q", m.Method)
		}
	}}, nil
}
