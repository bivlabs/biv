package processes_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/bivlabs/biv/core/internal/processes"
)

type terminalMessage struct {
	Command string
	Count   int
	Cols    int
	Rows    int
	Data    []byte
	PID     int
}

func helperIOCTL(fd uintptr, request uintptr, data unsafe.Pointer) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, request, uintptr(data))
	if errno != 0 {
		return errno
	}
	return nil
}

func TestPTYHelperProcess(t *testing.T) {
	if len(os.Args) < 3 || os.Args[len(os.Args)-2] != "pty-helper" {
		return
	}
	if err := runTerminalHelper(os.Args[len(os.Args)-1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	os.Exit(0)
}

func runTerminalHelper(socket string) error {
	for _, fd := range []uintptr{0, 1, 2} {
		var term syscall.Termios
		if err := helperIOCTL(fd, syscall.TIOCGETA, unsafe.Pointer(&term)); err != nil {
			return fmt.Errorf("fd %d is not a tty: %w", fd, err)
		}
	}
	var foreground int32
	if err := helperIOCTL(0, syscall.TIOCGPGRP, unsafe.Pointer(&foreground)); err != nil {
		return err
	}
	if int(foreground) != syscall.Getpgrp() {
		return fmt.Errorf("controlling tty foreground group = %d, want %d", foreground, syscall.Getpgrp())
	}
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return err
	}
	if err := tty.Close(); err != nil {
		return err
	}
	for _, name := range []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN"} {
		if _, present := os.LookupEnv(name); present {
			return fmt.Errorf("inherited filtered variable %s", name)
		}
	}
	var term syscall.Termios
	if err := helperIOCTL(0, syscall.TIOCGETA, unsafe.Pointer(&term)); err != nil {
		return err
	}
	term.Iflag &^= syscall.IGNBRK | syscall.BRKINT | syscall.PARMRK | syscall.ISTRIP |
		syscall.INLCR | syscall.IGNCR | syscall.ICRNL | syscall.IXON
	term.Oflag &^= syscall.OPOST
	term.Lflag &^= syscall.ECHO | syscall.ECHONL | syscall.ICANON | syscall.ISIG | syscall.IEXTEN
	term.Cflag &^= syscall.CSIZE | syscall.PARENB
	term.Cflag |= syscall.CS8
	term.Cc[syscall.VMIN], term.Cc[syscall.VTIME] = 1, 0
	if err := helperIOCTL(0, syscall.TIOCSETA, unsafe.Pointer(&term)); err != nil {
		return err
	}
	winches := make(chan os.Signal, 1)
	signal.Notify(winches, syscall.SIGWINCH)
	defer signal.Stop(winches)
	conn, err := net.DialTimeout("unix", socket, 5*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(terminalBound)); err != nil {
		return err
	}
	encoder, decoder := json.NewEncoder(conn), json.NewDecoder(conn)
	reportSize := func() error {
		var size [4]uint16
		if err := helperIOCTL(0, syscall.TIOCGWINSZ, unsafe.Pointer(&size[0])); err != nil {
			return err
		}
		return encoder.Encode(terminalMessage{Cols: int(size[1]), Rows: int(size[0]), PID: os.Getpid()})
	}
	if err := reportSize(); err != nil {
		return err
	}
	for {
		var message terminalMessage
		if err := decoder.Decode(&message); err != nil {
			return err
		}
		switch message.Command {
		case "secret-mode":
			term.Lflag |= syscall.ICANON
			term.Lflag &^= syscall.ECHO
			if err := helperIOCTL(0, syscall.TIOCSETA, unsafe.Pointer(&term)); err != nil {
				return err
			}
			if _, err := os.Stdout.Write([]byte("Password: ")); err != nil {
				return err
			}
			if err := encoder.Encode(terminalMessage{}); err != nil {
				return err
			}
		case "echo-on":
			term.Lflag |= syscall.ECHO
			if err := helperIOCTL(0, syscall.TIOCSETA, unsafe.Pointer(&term)); err != nil {
				return err
			}
			if err := encoder.Encode(terminalMessage{}); err != nil {
				return err
			}
		case "private-read":
			data, err := bufio.NewReader(os.Stdin).ReadBytes('\n')
			if err != nil {
				return err
			}
			if err := encoder.Encode(terminalMessage{Data: data}); err != nil {
				return err
			}
		case "prompt":
			if _, err := os.Stdout.Write(message.Data); err != nil {
				return err
			}
			if err := encoder.Encode(terminalMessage{}); err != nil {
				return err
			}
		case "size":
			if err := reportSize(); err != nil {
				return err
			}
		case "signal":
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			select {
			case <-winches:
			case <-ctx.Done():
				cancel()
				return errors.New("no kernel SIGWINCH")
			}
			cancel()
			if err := reportSize(); err != nil {
				return err
			}
		case "echo":
			data := make([]byte, message.Count)
			if _, err := io.ReadFull(os.Stdin, data); err != nil {
				return err
			}
			if _, err := os.Stdout.Write(data); err != nil {
				return err
			}
			if _, err := os.Stderr.Write([]byte{0xfe, 0, '\r', '\n'}); err != nil {
				return err
			}
			if err := encoder.Encode(terminalMessage{Data: data}); err != nil {
				return err
			}
		case "burst":
			n, err := os.Stdout.Write(bytes.Repeat([]byte{0xff}, message.Count))
			if err != nil {
				return err
			}
			return encoder.Encode(terminalMessage{Count: n})
		case "spawn":
			cmd := exec.Command(os.Args[0], "-test.run=^TestPTYHelperProcess$", "pty-helper", socket)
			cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
			if err := cmd.Start(); err != nil {
				return err
			}
			go func() { cmd.Wait() }()
		case "ignore-hup":
			signal.Ignore(syscall.SIGHUP)
			if err := encoder.Encode(terminalMessage{}); err != nil {
				return err
			}
		case "exit":
			return nil
		default:
			return fmt.Errorf("unknown helper command %q", message.Command)
		}
	}
}

const terminalBound = 2 * time.Minute

func terminalListener(t *testing.T) *net.UnixListener {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "biv-core-pty-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(dir, "ready"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	if err := listener.SetDeadline(time.Now().Add(terminalBound)); err != nil {
		t.Fatal(err)
	}
	return listener
}

func acceptTerminal(t *testing.T, listener *net.UnixListener) (net.Conn, *json.Decoder, terminalMessage) {
	t.Helper()
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(terminalBound)); err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(conn)
	var ready terminalMessage
	if err := decoder.Decode(&ready); err != nil {
		t.Fatal(err)
	}
	return conn, decoder, ready
}

func terminalCommand(t *testing.T, conn net.Conn, message terminalMessage) {
	t.Helper()
	if err := json.NewEncoder(conn).Encode(message); err != nil {
		t.Fatal(err)
	}
}

func terminalReply(t *testing.T, decoder *json.Decoder) terminalMessage {
	t.Helper()
	var reply terminalMessage
	if err := decoder.Decode(&reply); err != nil {
		t.Fatal(err)
	}
	return reply
}

func terminalRequest(t *testing.T, listener *net.UnixListener) (processes.Owner, processes.Start) {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return processes.Owner{RunID: "pty-run", SessionID: "session", Workspace: t.TempDir()},
		processes.Start{RequestID: "pty-start", Argv: []string{executable, "-test.run=^TestPTYHelperProcess$",
			"pty-helper", listener.Addr().String()}, Timeout: int(terminalBound / time.Second), PTY: true, Cols: 80, Rows: 24}
}
