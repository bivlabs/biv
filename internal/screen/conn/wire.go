package conn

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"

	p "github.com/bivlabs/biv/core/protocol"
)

var ErrDisconnected = errors.New("screen is disconnected")

type wire struct {
	net.Conn
	reader    *bufio.Reader
	stopClose func() bool
	mu        sync.Mutex
	serial    uint64
	pending   map[string]chan p.Message
	out       chan []byte
	done      chan struct{}
}

func newWire(ctx context.Context, c net.Conn) *wire {
	return &wire{Conn: c, reader: bufio.NewReaderSize(c, p.MaxMessageBytes),
		stopClose: context.AfterFunc(ctx, func() { c.Close() }),
		pending:   make(map[string]chan p.Message), out: make(chan []byte, 16), done: make(chan struct{})}
}

func (w *wire) close() {
	w.stopClose()
	w.Conn.Close()
}

func (w *wire) nextID() string {
	w.serial++
	return strconv.FormatUint(w.serial, 10)
}

func (w *wire) read() (p.Message, error) {
	line, err := w.reader.ReadSlice('\n')
	if err != nil {
		return p.Message{}, err
	}
	msg, fault := p.Decode(line)
	if fault != nil {
		return p.Message{}, fault
	}
	return msg, nil
}

func encode(id, method string, params any) ([]byte, error) {
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	return p.Encode(p.Message{ID: id, Method: method, Params: raw})
}

func (w *wire) write(line []byte) error {
	n, err := w.Write(line)
	if err == nil && n != len(line) {
		return io.ErrShortWrite
	}
	return err
}

func (w *wire) handshake(method string, params, result any) error {
	id := w.nextID()
	line, err := encode(id, method, params)
	if err != nil {
		return err
	}
	if err = w.write(line); err != nil {
		return err
	}
	m, err := w.read()
	if err != nil {
		return err
	}
	if m.Kind() != p.KindResponse || m.ID != id {
		return fmt.Errorf("unexpected reply to %s", method)
	}
	return decodeReply(m, result)
}

func decodeReply(m p.Message, result any) error {
	if m.Error != nil {
		return m.Error
	}
	return json.Unmarshal(m.Result, result)
}

func (w *wire) enqueue(line []byte) error {
	select {
	case <-w.done:
		return ErrDisconnected
	default:
	}
	select {
	case w.out <- line:
		return nil
	default:
		w.Conn.Close()
		return ErrDisconnected
	}
}

func (w *wire) begin(method string, params any) (string, <-chan p.Message, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.pending) >= 8 {
		return "", nil, &p.Error{Code: p.CodeBiv, Message: "Too many pending requests", Data: &p.ErrorData{Kind: p.ErrLimitReached}}
	}
	id := w.nextID()
	line, err := encode(id, method, params)
	if err != nil {
		return "", nil, err
	}
	if err = w.enqueue(line); err != nil {
		return "", nil, err
	}
	ch := make(chan p.Message, 1)
	w.pending[id] = ch
	return id, ch, nil
}

func (w *wire) respond(m p.Message) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	ch, ok := w.pending[m.ID]
	if !ok {
		return errors.New("reply has no pending request")
	}
	delete(w.pending, m.ID)
	ch <- m
	return nil
}

func (w *wire) cancel(id string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.pending[id] == nil {
		return nil
	}
	line, err := encode("", "request/cancel", p.CancelParams{ID: id})
	if err != nil {
		return err
	}
	return w.enqueue(line)
}

func (w *wire) writer() {
	for {
		select {
		case <-w.done:
			return
		case line := <-w.out:
			if w.write(line) != nil {
				w.Conn.Close()
				return
			}
		}
	}
}

func (w *wire) call(ctx context.Context, method string, params, result any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	id, ch, err := w.begin(method, params)
	if err != nil {
		return err
	}
	select {
	case m := <-ch:
		return decodeReply(m, result)
	case <-ctx.Done():
		if err := w.cancel(id); err != nil {
			return errors.Join(ctx.Err(), err)
		}
		return ctx.Err()
	case <-w.done:
		select {
		case m := <-ch:
			return decodeReply(m, result)
		default:
			return ErrDisconnected
		}
	}
}
