package terminal

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

func openLocalTerminal(source *os.File) (_ *localTerminal, err error) {
	conn, err := source.SyscallConn()
	if err != nil {
		return nil, err
	}
	control := func(request uintptr, pointer unsafe.Pointer) error {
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
	var original syscall.Termios
	if err := control(syscall.TIOCGETA, unsafe.Pointer(&original)); err != nil {
		return nil, fmt.Errorf("read local terminal mode: %w", err)
	}
	input, err := newTTYReader(source)
	if err != nil {
		return nil, err
	}
	raw := original
	raw.Iflag &^= syscall.IGNBRK | syscall.BRKINT | syscall.PARMRK | syscall.ISTRIP | syscall.INLCR | syscall.IGNCR | syscall.ICRNL | syscall.IXON
	raw.Oflag &^= syscall.OPOST
	raw.Lflag &^= syscall.ECHO | syscall.ECHONL | syscall.ICANON | syscall.ISIG | syscall.IEXTEN
	raw.Cflag &^= syscall.CSIZE | syscall.PARENB
	raw.Cflag |= syscall.CS8
	raw.Cc[syscall.VMIN], raw.Cc[syscall.VTIME] = 0, 0
	if err := control(syscall.TIOCSETA, unsafe.Pointer(&raw)); err != nil {
		return nil, errors.Join(err, input.Close(), control(syscall.TIOCSETA, unsafe.Pointer(&original)))
	}
	return &localTerminal{
		input: input,
		size: func() (int, int, error) {
			var size [4]uint16
			if err := control(syscall.TIOCGWINSZ, unsafe.Pointer(&size[0])); err != nil {
				return 0, 0, err
			}
			return int(size[1]), int(size[0]), nil
		},
		restore: func() error {
			closeErr := input.Close()
			if errors.Is(closeErr, os.ErrClosed) {
				closeErr = nil
			}
			return errors.Join(closeErr, control(syscall.TIOCSETA, unsafe.Pointer(&original)))
		},
	}, nil
}
