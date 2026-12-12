package terminal

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

func fixtureIOCTL(file *os.File, request uintptr, pointer unsafe.Pointer) error {
	conn, err := file.SyscallConn()
	if err != nil {
		return err
	}
	var errno syscall.Errno
	if err := conn.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, fd, request, uintptr(pointer))
	}); err != nil {
		return err
	}
	if errno != 0 {
		return errno
	}
	return nil
}

func fixtureTerminal(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY|syscall.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = master.Close() })
	for _, request := range []uintptr{0x20007454, 0x20007452} {
		if err := fixtureIOCTL(master, request, nil); err != nil {
			t.Fatal(err)
		}
	}
	var name [128]byte
	if err := fixtureIOCTL(master, 0x40807453, unsafe.Pointer(&name[0])); err != nil {
		t.Fatal(err)
	}
	slave, err := os.OpenFile(string(name[:bytes.IndexByte(name[:], 0)]), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = slave.Close() })
	size := [4]uint16{24, 80}
	if err := fixtureIOCTL(master, syscall.TIOCSWINSZ, unsafe.Pointer(&size[0])); err != nil {
		t.Fatal(err)
	}
	return master, slave
}

func TestLocalTerminalRawBytesCancellationAndModeRestoration(t *testing.T) {
	master, source := fixtureTerminal(t)
	var original syscall.Termios
	if err := fixtureIOCTL(source, syscall.TIOCGETA, unsafe.Pointer(&original)); err != nil {
		t.Fatal(err)
	}
	terminal, err := openLocalTerminal(source)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := terminal.restore(); err != nil {
			t.Error(err)
		}
	})
	cols, rows, err := terminal.size()
	if err != nil || cols != 80 || rows != 24 {
		t.Fatalf("terminal size: %d %d %v", cols, rows, err)
	}
	waiter := terminal.input.(*ttyReader)
	events := make([]syscall.Kevent_t, 2)
	if count, err := syscall.Kevent(waiter.queue, nil, events, &syscall.Timespec{}); err != nil || count != 0 {
		t.Fatalf("idle raw input would spin rather than block for bytes: %d %v", count, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	raw := []byte{3, 0, 0xff, '\n'}
	read := make(chan error, 1)
	got := make([]byte, len(raw))
	go func() {
		_, err := io.ReadFull(terminal.input, got)
		read <- err
	}()
	if _, err := master.Write(raw); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-read:
		if err != nil || !bytes.Equal(got, raw) {
			t.Fatalf("raw bytes transformed: %x %v", got, err)
		}
	case <-ctx.Done():
		t.Fatal("raw input blocked despite complete input")
	}
	go func() {
		_, err := terminal.input.Read(make([]byte, 1))
		read <- err
	}()
	if err := terminal.restore(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-read:
		if !errors.Is(err, os.ErrClosed) {
			t.Fatalf("owned reader did not close: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("reader survived terminal restoration")
	}
	var restored syscall.Termios
	if err := fixtureIOCTL(source, syscall.TIOCGETA, unsafe.Pointer(&restored)); err != nil || restored != original {
		t.Fatalf("terminal mode not restored: %+v != %+v (%v)", restored, original, err)
	}
	if _, err := source.Stat(); err != nil {
		t.Fatalf("bridge closed caller-owned stdin: %v", err)
	}
}

func TestTerminalInputDoesNotChangeSharedOutputBlockingFlags(t *testing.T) {
	_, source := fixtureTerminal(t)
	conn, err := source.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var setupErr error
	var outputFD int
	if err := conn.Control(func(fd uintptr) {
		setupErr = syscall.SetNonblock(int(fd), false)
		if setupErr == nil {
			outputFD, setupErr = syscall.Dup(int(fd))
		}
	}); err != nil || setupErr != nil {
		t.Fatalf("shared terminal setup: %v %v", err, setupErr)
	}
	output := os.NewFile(uintptr(outputFD), "shared-output")
	defer output.Close()
	terminal, err := openLocalTerminal(source)
	if err != nil {
		t.Fatal(err)
	}
	defer terminal.restore()
	outConn, err := output.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var flags uintptr
	var errno syscall.Errno
	if err := outConn.Control(func(fd uintptr) {
		flags, _, errno = syscall.Syscall(syscall.SYS_FCNTL, fd, syscall.F_GETFL, 0)
	}); err != nil || errno != 0 {
		t.Fatalf("read output flags: %v %v", err, errno)
	}
	if flags&syscall.O_NONBLOCK != 0 {
		t.Fatal("input attachment changed stdout's shared file description to nonblocking")
	}
}
