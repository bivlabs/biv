package claudecode

import (
	"errors"
	"fmt"
	"io"
	"net"
)

const (
	BridgeSocketEnv = "BIV_CORE_BRIDGE_SOCKET"
	BridgeTokenEnv  = "BIV_CORE_BRIDGE_TOKEN"
)

func Pipe(socket, token string, in io.Reader, out io.Writer) error {
	if socket == "" || token == "" {
		return errors.New("the MCP bridge is started by Claude Code, not by hand")
	}
	conn, err := net.Dial("unix", socket)
	if err != nil {
		return fmt.Errorf("reach the core: %w", err)
	}
	defer conn.Close()
	if _, err := fmt.Fprintln(conn, token); err != nil {
		return err
	}
	done := make(chan error, 2)
	go func() {
		_, err := io.Copy(conn, in)
		if unix, ok := conn.(*net.UnixConn); ok {
			err = errors.Join(err, unix.CloseWrite())
		}
		done <- err
	}()
	go func() {
		_, err := io.Copy(out, conn)
		done <- err
	}()
	return errors.Join(<-done, <-done)
}
