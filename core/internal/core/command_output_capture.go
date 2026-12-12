package core

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"hash"

	"github.com/bivlabs/biv/core/internal/tools"
)

const (
	commandLimit     = 8 << 20
	commandRunLimit  = 32 << 20
	commandChunkSize = 64 << 10
)

type CommandOutputChunk struct {
	CaptureID  string `json:"capture_id"`
	ToolCallID string `json:"tool_call_id"`
	Offset     int64  `json:"offset_bytes"`
	Size       int    `json:"size_bytes"`
	Data       string `json:"data_base64"`
}

type CommandChunkRef struct {
	Sequence uint64 `json:"sequence"`
	Offset   int64  `json:"offset_bytes"`
	Size     int    `json:"size_bytes"`
	SHA256   string `json:"sha256"`
}

type CommandOutputManifest struct {
	CaptureID    string            `json:"capture_id"`
	ToolCallID   string            `json:"tool_call_id"`
	SHA256       string            `json:"sha256"`
	TotalBytes   int64             `json:"total_bytes"`
	CaptureState string            `json:"capture_state"`
	Chunks       []CommandChunkRef `json:"chunks"`
}

func (j *journal) newCommandCapture(callID string) tools.CommandCapture {
	j.mu.Lock()
	defer j.mu.Unlock()
	budget := min(commandLimit, max(0, commandRunLimit-j.index.commandBytes))
	tail := min(commandChunkSize, (budget+1)/2)
	return &outputCapture{j: j, digest: sha256.New(), headLeft: budget - tail, tailLimit: tail,
		manifest: CommandOutputManifest{CaptureID: rand.Text(), ToolCallID: callID}}
}

type outputCapture struct {
	j                   *journal
	digest              hash.Hash
	manifest            CommandOutputManifest
	headLeft, tailLimit int
	head, tail          []byte
	cursor              int
	offset              int64
	err                 error
}

func (c *outputCapture) PreviewTailNeeded() bool {
	return c.tailLimit == 0 || c.err != nil
}

func (c *outputCapture) Write(p []byte) (int, error) {
	n := len(p)
	c.digest.Write(p)
	c.manifest.TotalBytes += int64(n)
	for c.err == nil && c.headLeft > 0 && len(p) > 0 {
		take := min(c.headLeft, commandChunkSize-len(c.head), len(p))
		c.head = append(c.head, p[:take]...)
		c.headLeft -= take
		p = p[take:]
		if len(c.head) == commandChunkSize || c.headLeft == 0 {
			c.flushHead()
		}
	}
	if c.err != nil || c.tailLimit == 0 {
		return n, nil
	}
	if len(p) >= c.tailLimit {
		c.tail = append(c.tail[:0], p[len(p)-c.tailLimit:]...)
		c.cursor = 0
	} else if len(p) != 0 {
		take := min(c.tailLimit-len(c.tail), len(p))
		c.tail = append(c.tail, p[:take]...)
		p = p[take:]
		if len(p) > 0 {
			k := copy(c.tail[c.cursor:], p)
			copy(c.tail, p[k:])
			c.cursor = (c.cursor + len(p)) % c.tailLimit
		}
	}
	return n, nil
}

func (c *outputCapture) flushHead() {
	c.persist(c.offset, c.head)
	c.offset += int64(len(c.head))
	c.head = c.head[:0]
}

func (c *outputCapture) persist(offset int64, data []byte) {
	if c.err != nil || len(data) == 0 {
		return
	}
	c.j.mu.Lock()
	defer c.j.mu.Unlock()
	event, err := c.j.appendLocked(Event{Kind: "command_output_chunk", OutputChunk: &CommandOutputChunk{
		CaptureID: c.manifest.CaptureID, ToolCallID: c.manifest.ToolCallID, Offset: offset, Size: len(data), Data: base64.StdEncoding.EncodeToString(data)}})
	if err != nil {
		c.err = err
		return
	}
	sum := sha256.Sum256(data)
	c.manifest.Chunks = append(c.manifest.Chunks, CommandChunkRef{event.Sequence, offset, len(data), hex.EncodeToString(sum[:])})
}

func (c *outputCapture) Finish(drained bool) (*tools.CommandOutputRef, string, error) {
	c.flushHead()
	tailStart := c.manifest.TotalBytes - int64(len(c.tail))
	c.persist(tailStart, append(c.tail[c.cursor:len(c.tail):len(c.tail)], c.tail[:c.cursor]...))
	if c.err != nil {
		return nil, "unavailable", c.err
	}
	c.manifest.SHA256 = hex.EncodeToString(c.digest.Sum(nil))
	c.manifest.CaptureState = "partial"
	if drained && tailStart == c.offset {
		c.manifest.CaptureState = "complete"
	}
	c.j.mu.Lock()
	defer c.j.mu.Unlock()
	event, err := c.j.appendLocked(Event{Kind: "command_output_finalized", OutputManifest: &c.manifest})
	if err != nil {
		return nil, "unavailable", err
	}
	return &tools.CommandOutputRef{Sequence: event.Sequence, SHA256: c.manifest.SHA256, TotalBytes: c.manifest.TotalBytes}, c.manifest.CaptureState, nil
}
