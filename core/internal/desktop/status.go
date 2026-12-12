package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const statusName = "status.sock"

func (l *Listener) ListenStatus() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return net.ErrClosed
	}
	if l.status != nil {
		return nil
	}
	sock, err := bindSocket(filepath.Join(l.dir, statusName))
	if err != nil {
		return err
	}
	l.status = sock
	l.wg.Go(func() {
		for {
			conn, err := sock.Accept()
			if err != nil {
				return
			}
			l.mu.Lock()
			perms := l.reportLocked()
			l.mu.Unlock()
			if conn.SetWriteDeadline(time.Now().Add(time.Second)) == nil {
				json.NewEncoder(conn).Encode(perms)
			}
			conn.Close()
		}
	})
	return nil
}

func ReportedPermissions(ctx context.Context, helperDir string) (*Permissions, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	conn, err := new(net.Dialer).DialContext(ctx, "unix", filepath.Join(helperDir, statusName))
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	var p *Permissions
	if err := json.NewDecoder(io.LimitReader(conn, 1024)).Decode(&p); err != nil {
		return nil, errors.Join(ctx.Err(), err)
	}
	return p, nil
}
