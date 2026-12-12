package service

import (
	"fmt"

	"github.com/bivlabs/biv/core/internal/core"
	p "github.com/bivlabs/biv/core/protocol"
)

func toolMaskFrom(o *p.TurnOptions) (*core.ToolMask, *core.ToolsOff, error) {
	if o == nil {
		return nil, nil, nil
	}
	var off *core.ToolsOff
	if groups := planGroupsOff(o); groups != nil {
		off = &core.ToolsOff{Groups: groups}
	}
	if o.Tools == nil && !o.NoTools {
		return nil, off, nil
	}
	if o.NoTools == (len(o.Tools) != 0) {
		return nil, nil, fmt.Errorf("%w: a turn names 1 to %d tools or offers none, not both", core.ErrInvalid, p.MaxTurnTools)
	}
	return &core.ToolMask{Tools: o.Tools}, off, nil
}

type toolOffer struct {
	called bool
	names  map[string]bool
}

func (o *toolOffer) observe(ev core.Event) {
	if o.names == nil {
		o.names = map[string]bool{}
	}
	if ev.Kind == "context_prefix" && ev.Prefix != nil {
		for _, tool := range ev.Prefix.Tools {
			o.names[tool.Name] = true
		}
	}
	if m := ev.ModelRequest; ev.Kind == "model_request" && m != nil {
		o.called = true
		o.names["search_web"] = o.names["search_web"] || m.WebSearch
		o.names["image_generation"] = o.names["image_generation"] || m.ImageGeneration
	}
}

func (o *toolOffer) notOffered(mask *core.ToolMask) []string {
	if mask == nil || !o.called {
		return nil
	}
	var out []string
	for _, name := range mask.Tools {
		if !o.names[name] {
			out = append(out, name)
		}
	}
	return out
}
