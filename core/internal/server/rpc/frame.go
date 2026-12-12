package rpc

import (
	"bufio"
	"errors"
	"net"
	"time"

	"github.com/bivlabs/biv/core/protocol"
)

type frame struct {
	message protocol.Message
	fault   *protocol.Error
}

func readFrame(reader *bufio.Reader) (frame, error) {
	var line []byte
	for {
		part, err := reader.ReadSlice('\n')
		n := len(line) + len(part)
		if n > protocol.MaxMessageBytes || n == protocol.MaxMessageBytes && err != nil {
			return frame{fault: &protocol.Error{Code: protocol.CodeInvalidRequest, Message: "Message is too large",
				Data: &protocol.ErrorData{Kind: protocol.ErrTooLarge}}}, nil
		}
		if err == nil {
			if len(line) != 0 {
				part = append(line, part...)
			}
			m, fault := protocol.Decode(part)
			return frame{m, fault}, nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return frame{}, err
		}
		line = append(line, part...)
	}
}

func writeMessage(conn net.Conn, m protocol.Message) bool {
	line, err := protocol.Encode(m)
	if err != nil {
		var fault *protocol.Error
		if !errors.As(err, &fault) {
			fault = &protocol.Error{Code: protocol.CodeInternal, Message: "Could not encode response"}
		}
		line, err = protocol.Encode(protocol.Message{ID: m.ID, Error: fault})
	}
	if err != nil || conn.SetWriteDeadline(time.Now().Add(10*time.Second)) != nil {
		return false
	}
	_, err = conn.Write(line)
	return err == nil
}
