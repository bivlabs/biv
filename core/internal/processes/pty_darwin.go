package processes

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"
	"unsafe"
)

const (
	tiocPTYGrant  = 0x20007454
	tiocPTYName   = 0x40807453
	tiocPTYUnlock = 0x20007452
)

func openPTY(cols, rows int) (master, slave *os.File, err error) {
	master, err = os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("open PTY: %w", err)
	}
	ready := false
	defer func() {
		if !ready {
			err = errors.Join(err, master.Close())
			if slave != nil {
				err = errors.Join(err, slave.Close())
			}
		}
	}()
	if err = master.SetDeadline(time.Time{}); err != nil {
		return master, nil, fmt.Errorf("PTY deadlines unavailable: %w", err)
	}
	if err = terminalIOCTL(master, tiocPTYGrant, nil); err != nil {
		return master, nil, err
	}
	if err = terminalIOCTL(master, tiocPTYUnlock, nil); err != nil {
		return master, nil, err
	}
	var name [128]byte
	if err = terminalIOCTL(master, tiocPTYName, unsafe.Pointer(&name[0])); err != nil {
		return master, nil, err
	}
	end := bytes.IndexByte(name[:], 0)
	if end <= 0 {
		return master, nil, fmt.Errorf("%w: invalid PTY slave name", ErrInvalid)
	}
	slave, err = os.OpenFile(string(name[:end]), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return master, nil, fmt.Errorf("open PTY slave: %w", err)
	}
	if err = resizePTY(master, cols, rows); err != nil {
		return master, slave, err
	}
	ready = true
	return master, slave, nil
}

func resizePTY(master *os.File, cols, rows int) error {
	size := [4]uint16{uint16(rows), uint16(cols), 0, 0}
	return terminalIOCTL(master, syscall.TIOCSWINSZ, unsafe.Pointer(&size[0]))
}

func privateTerminal(master *os.File) error {
	var state syscall.Termios
	if err := terminalIOCTL(master, syscall.TIOCGETA, unsafe.Pointer(&state)); err != nil {
		return err
	}
	if state.Lflag&syscall.ECHO != 0 || state.Lflag&syscall.ICANON == 0 ||
		state.Iflag&(syscall.ISTRIP|syscall.INLCR) != 0 {
		return fmt.Errorf("%w: private input requires a non-echoing canonical terminal", ErrConflict)
	}
	return nil
}

func terminalEchoDisabled(master *os.File) (bool, error) {
	var state syscall.Termios
	if err := terminalIOCTL(master, syscall.TIOCGETA, unsafe.Pointer(&state)); err != nil {
		return false, err
	}
	return state.Lflag&syscall.ECHO == 0, nil
}

func terminalIOCTL(file *os.File, request uintptr, argument unsafe.Pointer) error {
	conn, err := file.SyscallConn()
	if err != nil {
		return err
	}
	var errno syscall.Errno
	if err := conn.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, fd, request, uintptr(argument))
	}); err != nil {
		return err
	}
	if errno != 0 {
		return fmt.Errorf("terminal ioctl %#x: %w", request, errno)
	}
	return nil
}
