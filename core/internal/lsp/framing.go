package lsp

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

func readFrame(r *bufio.Reader) ([]byte, error) {
	size, length := 0, -1
	for {
		line, err := r.ReadSlice('\n')
		size += len(line)
		if size > maxHeader || err == bufio.ErrBufferFull {
			return nil, fmt.Errorf("%w: header exceeds 8 KiB", ErrLimit)
		}
		if err != nil {
			return nil, err
		}
		if !bytes.HasSuffix(line, []byte("\r\n")) {
			return nil, fmt.Errorf("%w: header requires CRLF", ErrProtocol)
		}
		for _, b := range line {
			if b > 127 {
				return nil, fmt.Errorf("%w: non-ASCII header", ErrProtocol)
			}
		}
		if len(line) == 2 {
			break
		}
		key, value, ok := strings.Cut(string(line[:len(line)-2]), ":")
		if !ok {
			return nil, fmt.Errorf("%w: malformed header", ErrProtocol)
		}
		if strings.EqualFold(key, "Content-Length") {
			if length >= 0 {
				return nil, fmt.Errorf("%w: duplicate Content-Length", ErrProtocol)
			}
			value = strings.TrimSpace(value)
			if value == "" || strings.IndexFunc(value, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
				return nil, fmt.Errorf("%w: invalid Content-Length", ErrProtocol)
			}
			n, err := strconv.ParseUint(value, 10, 32)
			if err != nil || n > maxBody {
				return nil, fmt.Errorf("%w: body exceeds 4 MiB", ErrLimit)
			}
			length = int(n)
		}
	}
	if length < 1 {
		return nil, fmt.Errorf("%w: missing or empty Content-Length", ErrProtocol)
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	if !utf8.Valid(body) {
		return nil, fmt.Errorf("%w: body is not UTF-8", ErrProtocol)
	}
	return body, nil
}

func (s *session) write(ctx context.Context, body []byte) error {
	if len(body) > maxBody {
		return ErrLimit
	}
	select {
	case s.writer <- struct{}{}:
		defer func() { <-s.writer }()
	case <-ctx.Done():
		return ctx.Err()
	case <-s.ctx.Done():
		return ErrUnavailable
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.ctx.Err(); err != nil {
		return ErrUnavailable
	}
	deadline := time.Now().Add(writeMax)
	if err := s.stdin.SetWriteDeadline(deadline); err != nil {
		s.fail(err)
		return err
	}
	interrupted := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		if err := s.stdin.SetWriteDeadline(time.Now()); err != nil {
			s.fail(err)
		}
		close(interrupted)
	})
	frame := append([]byte(fmt.Sprintf("Content-Length: %d\r\n\r\n", len(body))), body...)
	n, err := s.stdin.Write(frame)
	if !stop() {
		<-interrupted
	}
	if err == nil && n != len(frame) {
		err = io.ErrShortWrite
	}
	if err != nil {
		if n > 0 || ctx.Err() == nil {
			s.fail(err)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return err
}
