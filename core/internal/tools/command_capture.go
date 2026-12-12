package tools

import "io"

type CommandOutputRef struct {
	Sequence   uint64 `json:"sequence"`
	SHA256     string `json:"sha256"`
	TotalBytes int64  `json:"total_bytes"`
}

type CommandCapture interface {
	io.Writer
	Finish(drained bool) (*CommandOutputRef, string, error)
	PreviewTailNeeded() bool
}

type commandDrain struct {
	io.Writer
	eof bool
}

func (d *commandDrain) ReadFrom(r io.Reader) (int64, error) {
	n, err := io.Copy(d.Writer, r)
	d.eof = err == nil
	return n, err
}
