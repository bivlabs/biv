package terminal

import (
	"errors"
	"io"
	"os"
	"sync"
	"syscall"
)

type ttyReader struct {
	fd     int
	queue  int
	wake   [2]int
	mu     sync.Mutex
	readMu sync.Mutex
	closed bool
}

func newTTYReader(source *os.File) (*ttyReader, error) {
	conn, err := source.SyscallConn()
	if err != nil {
		return nil, err
	}
	fd := -1
	var dupErr error
	if err := conn.Control(func(original uintptr) {
		fd, dupErr = syscall.Dup(int(original))
	}); err != nil {
		return nil, err
	}
	if dupErr != nil {
		return nil, dupErr
	}
	syscall.CloseOnExec(fd)
	queue, err := syscall.Kqueue()
	if err != nil {
		return nil, errors.Join(err, syscall.Close(fd))
	}
	syscall.CloseOnExec(queue)
	reader := &ttyReader{fd: fd, queue: queue}
	if err := syscall.Pipe(reader.wake[:]); err != nil {
		return nil, errors.Join(err, syscall.Close(queue), syscall.Close(fd))
	}
	syscall.CloseOnExec(reader.wake[0])
	syscall.CloseOnExec(reader.wake[1])
	changes := []syscall.Kevent_t{
		{Ident: uint64(fd), Filter: syscall.EVFILT_READ, Flags: syscall.EV_ADD | syscall.EV_ENABLE},
		{Ident: uint64(reader.wake[0]), Filter: syscall.EVFILT_READ, Flags: syscall.EV_ADD | syscall.EV_ENABLE},
	}
	if _, err := syscall.Kevent(queue, changes, nil, nil); err != nil {
		return nil, errors.Join(err, syscall.Close(reader.wake[0]), syscall.Close(reader.wake[1]), syscall.Close(queue), syscall.Close(fd))
	}
	return reader, nil
}

func (r *ttyReader) isClosed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closed
}

func (r *ttyReader) Read(data []byte) (int, error) {
	if len(data) == 0 {
		return 0, nil
	}
	r.readMu.Lock()
	defer r.readMu.Unlock()
	events := make([]syscall.Kevent_t, 2)
	for {
		if r.isClosed() {
			return 0, os.ErrClosed
		}
		n, err := syscall.Kevent(r.queue, nil, events, nil)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			return 0, err
		}
		if r.isClosed() {
			return 0, os.ErrClosed
		}
		for _, event := range events[:n] {
			if event.Ident == uint64(r.wake[0]) {
				return 0, os.ErrClosed
			}
			if event.Flags&syscall.EV_ERROR != 0 {
				return 0, syscall.Errno(event.Data)
			}
			count, err := syscall.Read(r.fd, data)
			if errors.Is(err, syscall.EINTR) || errors.Is(err, syscall.EAGAIN) {
				continue
			}
			if count > 0 || err != nil {
				return count, err
			}
			if event.Flags&syscall.EV_EOF != 0 {
				return 0, io.EOF
			}
		}
	}
}

func (r *ttyReader) Close() error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return os.ErrClosed
	}
	r.closed = true
	var wakeErr error
	for {
		_, wakeErr = syscall.Write(r.wake[1], []byte{1})
		if !errors.Is(wakeErr, syscall.EINTR) {
			break
		}
	}
	r.mu.Unlock()
	r.readMu.Lock()
	defer r.readMu.Unlock()
	return errors.Join(wakeErr, syscall.Close(r.fd), syscall.Close(r.wake[0]), syscall.Close(r.wake[1]), syscall.Close(r.queue))
}
