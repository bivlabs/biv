package processes

import (
	"bytes"
	"fmt"
	"hash"
)

type secretSequences struct{ first, latest uint64 }

type processIndex struct {
	inputs       map[string]uint64
	inputBytes   int
	resizes      map[string][]uint64
	secrets      map[string]secretSequences
	promptHash   hash.Hash
	promptTail   []byte
	promptOutput uint64
}

func (p *session) indexEvent(event Event) {
	if event.Process != nil {
		p.record = *event.Process
	}
	p.record.Sequence = event.Sequence
	p.outputBytes += len(event.Data)
	if event.Kind == "input_queued" && event.Input != nil {
		if p.index.inputs[event.Input.RequestID] == 0 {
			p.index.inputs[event.Input.RequestID] = event.Sequence
		}
		p.index.inputBytes += len(event.Input.Data)
	}
	if event.Resize != nil {
		id := event.Resize.RequestID
		p.index.resizes[id] = append(p.index.resizes[id], event.Sequence)
	}
	if event.Secret != nil {
		id := event.Secret.RequestID
		sequences := p.index.secrets[id]
		if sequences.first == 0 {
			sequences.first = event.Sequence
		}
		sequences.latest = event.Sequence
		p.index.secrets[id] = sequences
	}
	if event.Kind == "output" && event.Stream == "pty" {
		p.index.promptHash.Write(event.Data)
		p.index.promptTail = append(p.index.promptTail, event.Data...)
		if len(p.index.promptTail) > 4096 {
			p.index.promptTail = bytes.Clone(p.index.promptTail[len(p.index.promptTail)-4096:])
		}
		p.index.promptOutput = event.Sequence
	}
}

func (p *session) promptOutput() (string, []byte) {
	return fmt.Sprintf("%x", p.index.promptHash.Sum(nil)), bytes.Clone(p.index.promptTail)
}
