package rpc

import (
	"errors"
	"slices"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/service"
	p "github.com/bivlabs/biv/core/protocol"
)

func (c *consumer) presentResult(run core.Run, card p.Item) {
	v := c.v
	v.mu.Lock()
	var candidates []*service.PreviewPresenter
	for s := range v.screens {
		if s.installed && s.presenter != nil {
			candidates = append(candidates, s.presenter)
		}
	}
	v.mu.Unlock()
	if elected := service.ElectPresenter(run, candidates); elected != nil {
		c.presentations.Go(func() {
			if err := elected.Open(c.preview, run, card.ID); errors.Is(err, service.ErrPreviewRefused) {
				card.Text += "\n" + err.Error()
				card.Detail = new(*card.Detail)
				card.Detail.Evidence = new(*card.Detail.Evidence)
				card.Detail.Evidence.Lines = append(slices.Clone(card.Detail.Evidence.Lines), p.EvidenceLine{Text: err.Error(), Mark: "unchecked"})
				v.mu.Lock()
				defer v.mu.Unlock()
				for s := range v.screens {
					if s.presenter == elected && !s.closed && v.err == nil {
						_ = v.applyLocked(core.Event{}, []present.Change{{Kind: present.ItemUpdated, Item: &card}}, true)
						break
					}
				}
			}
		})
	}
}

func RegisterPreview(s *Server, ops *service.Threads) error {
	if ops == nil || ops.PreviewWindow == nil || s.methods["session/attach"] != nil {
		return errors.New("register a preview window before the ordered view")
	}
	err := s.Register("preview/open", method(ops.OpenPreview))
	if err == nil {
		s.preview = ops
	}
	return err
}
