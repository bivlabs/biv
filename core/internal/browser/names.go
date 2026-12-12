package browser

import (
	"context"
	"slices"
	"strings"
)

const sweepNamesMax = 200

var (
	sweepFieldRoles   = map[string]bool{"textbox": true, "searchbox": true, "combobox": true, "listbox": true, "checkbox": true, "radio": true, "switch": true, "slider": true, "spinbutton": true}
	sweepControlRoles = map[string]bool{"button": true, "link": true, "menuitem": true, "tab": true}
)

func sweepNames(ctx context.Context, p *Page) ([]SweepFinding, error) {
	doc, err := p.axTree(ctx, p.session, map[string]any{})
	if err != nil {
		return nil, err
	}
	type missing struct {
		kind    string
		backend int
	}
	var found []missing
	for _, n := range doc.nodes {
		if n.Ignored || n.Backend == 0 || strings.TrimSpace(n.Name.text()) != "" {
			continue
		}
		switch role := n.Role.text(); {
		case sweepFieldRoles[role]:
			found = append(found, missing{"unlabeled", n.Backend})
		case sweepControlRoles[role]:
			found = append(found, missing{"unnamed", n.Backend})
		}
	}
	if len(found) == 0 {
		return nil, nil
	}
	slices.SortFunc(found, func(a, b missing) int { return a.backend - b.backend })
	found = found[:min(len(found), sweepNamesMax)]
	backends := make([]int, len(found))
	for i, m := range found {
		backends[i] = m.backend
	}
	var boxes []struct {
		Element string `json:"element"`
		Box     *Rect  `json:"box"`
	}
	if err := p.callNodes(ctx, sweepNodeBoxes, nil, backends, &boxes); err != nil {
		return nil, err
	}
	var out []SweepFinding
	for i, b := range boxes {
		if i < len(found) && b.Box != nil {
			out = append(out, SweepFinding{Kind: found[i].kind, Element: b.Element, Box: *b.Box})
		}
	}
	return out, nil
}

const sweepNodeBoxes = `function(options, ...nodes) {
` + jsLabel + `
return nodes.map(e => {
  const r = e.getBoundingClientRect();
  return {element: label(e), box: r.width > 0 && r.height > 0 ? {x: r.left + scrollX, y: r.top + scrollY, width: r.width, height: r.height} : null};
});
}`
