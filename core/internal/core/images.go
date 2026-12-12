package core

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sync"

	"github.com/bivlabs/biv/core/internal/agent/runtools"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

func (e *Engine) resolveImages(ctx context.Context, refs []images.Ref) (map[string][]byte, error) {
	if err := images.ValidateSelection(refs); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	data := make(map[string][]byte, len(refs))
	for _, ref := range refs {
		observed, bytes, err := e.Images.Get(ctx, ref.ID)
		if err != nil {
			return nil, err
		}
		observed.Name = ref.Name
		if observed != ref {
			return nil, fmt.Errorf("%w: image %s metadata does not match stored bytes", ErrInvalid, ref.ID)
		}
		data[ref.ID] = bytes
	}
	return data, nil
}

const (
	maxResultImages     = 3
	maxResultImageBytes = 6 << 20
)

func (r runTools) storeImage(ctx context.Context, name, mediaType string, data []byte) (images.Ref, error) {
	extension := ".png"
	if mediaType == "image/jpeg" {
		extension = ".jpg"
	}
	return r.engine.Images.PutScoped(ctx, r.run.Request.Workspace, name+extension, data)
}

type resultImageBox struct {
	mu    sync.Mutex
	calls map[string][]images.Ref
}

func (b *resultImageBox) put(run RunID, call string, refs []images.Ref) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.calls == nil {
		b.calls = make(map[string][]images.Ref)
	}
	b.calls[string(run)+"\x00"+call] = refs
}

func (b *resultImageBox) take(run RunID, call string) []images.Ref {
	b.mu.Lock()
	defer b.mu.Unlock()
	key := string(run) + "\x00" + call
	refs := b.calls[key]
	delete(b.calls, key)
	return refs
}

func (r runTools) takeResultImages(call string) []images.Ref {
	return r.engine.resultImages.take(r.run.ID, call)
}

func picturesLocalMark(n int) string {
	return fmt.Sprintf("\n[%d picture(s) withheld: the person asked that pictures not be sent out. "+
		"Work from the text, and do not try another way to send or show them.]", n)
}

func picturesLocalInput(e *Engine, j *journal, input provider.Input) (provider.Input, error) {
	if e.config.PicturesLocal == nil || !e.config.PicturesLocal() {
		return input, nil
	}
	messages, fresh := slices.Clone(input.Messages), 0
	j.mu.Lock()
	for i, m := range messages {
		refs := slices.Concat(m.Images, m.ResultImages)
		if len(refs) == 0 {
			continue
		}
		for _, ref := range refs {
			if !j.picturesKept[ref.ID] {
				if j.picturesKept == nil {
					j.picturesKept = map[string]bool{}
				}
				j.picturesKept[ref.ID] = true
				fresh++
			}
		}
		m.Content += picturesLocalMark(len(refs))
		m.Images, m.ResultImages, m.PicturesWithheld = nil, nil, len(refs)
		messages[i] = m
	}
	j.mu.Unlock()
	input.Messages, input.ImageData = messages, nil
	if fresh == 0 {
		return input, nil
	}
	return input, j.append(Event{Kind: "pictures_kept", PicturesKept: &protocol.PicturesKept{Count: fresh}})
}

func picturesLocalHeld(j *journal, backend provider.Backend, input provider.Input) error {
	holder, ok := backend.(provider.PictureHolder)
	withheld := slices.ContainsFunc(input.Messages, func(m provider.Message) bool { return m.PicturesWithheld > 0 })
	if !ok || !withheld || !holder.HoldsPictures(input) {
		return nil
	}
	j.mu.Lock()
	told := j.picturesHeld
	j.picturesHeld = true
	j.mu.Unlock()
	if told {
		return nil
	}
	return j.append(Event{Kind: "pictures_held"})
}

func bindPicturesLocal(r runTools, snap toolSnapshot) (toolSnapshot, error) {
	set := r.engine.config.SetPicturesLocal
	if set == nil || !loopTree(r.engine, r.run) {
		return snap, nil
	}
	q := r.run.Request
	person := q.Loop.Version == 1 && r.run.ParentRunID == "" && q.Reminder == nil && !q.unattended() &&
		r.run.Attendance != protocol.Unattended
	return runtools.BindPicturesLocal(snap, runtools.PicturesLocalScope{Set: set, Person: person})
}

func (e *Engine) withResultImages(ctx context.Context, input provider.Input) (map[string][]byte, error) {
	data, copied, count, total := input.ImageData, false, 0, 0
	for i := len(input.Messages) - 1; i >= 0 && count < maxResultImages; i-- {
		refs := input.Messages[i].ResultImages
		for j := len(refs) - 1; j >= 0 && count < maxResultImages; j-- {
			ref := refs[j]
			if total+ref.Bytes > maxResultImageBytes {
				return data, nil
			}
			stored, bytes, err := e.Images.Get(ctx, ref.ID)
			if err != nil {
				return nil, err
			}
			stored.Name = ref.Name
			if stored != ref {
				return nil, fmt.Errorf("%w: image %s metadata does not match stored bytes", ErrInvalid, ref.ID)
			}
			if !copied {
				data, copied = maps.Clone(data), true
				if data == nil {
					data = make(map[string][]byte)
				}
			}
			data[ref.ID] = bytes
			count, total = count+1, total+ref.Bytes
		}
	}
	return data, nil
}
