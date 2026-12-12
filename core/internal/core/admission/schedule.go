package admission

func (p *Pool) dispatch() {
	if p.closed {
		return
	}
	pending := make([]*request, 0, p.waiting)
	for _, bucket := range p.workspaces {
		pending = append(pending, bucket.pending...)
	}
	for _, r := range pending {
		if err := r.ctx.Err(); err != nil {
			p.cancel(r, err)
		}
	}
	for len(p.active) < p.limits.Total {
		var selected *request
		for i, bucket := range p.workspaces {
			var interactive, background *request
			for _, r := range bucket.pending {
				if p.reason(r.entry.Owner) != "" {
					continue
				}
				if r.entry.Interactive {
					if interactive == nil {
						interactive = r
					}
				} else if background == nil {
					background = r
				}
			}
			selected = background
			if interactive != nil && (background == nil || bucket.bypasses < 3) {
				selected = interactive
			}
			if selected == nil {
				continue
			}
			if selected.entry.Interactive && background != nil {
				bucket.bypasses++
			} else {
				bucket.bypasses = 0
			}
			p.workspaces = append(p.workspaces[:i], p.workspaces[i+1:]...)
			p.workspaces = append(p.workspaces, bucket)
			p.removeWaiting(selected)
			p.grant(selected)
			break
		}
		if selected == nil {
			return
		}
	}
}

func (p *Pool) reason(owner Owner) string {
	if len(p.active) >= p.limits.Total {
		return "global_limit"
	}
	workspaceActive := 0
	profileBusy := false
	for _, r := range p.active {
		if r.entry.Workspace == owner.Workspace {
			workspaceActive++
		}
		if owner.ExclusiveKey != "" && r.entry.ExclusiveKey == owner.ExclusiveKey {
			profileBusy = true
		}
	}
	if workspaceActive >= p.limits.PerWorkspace {
		return "workspace_limit"
	}
	if profileBusy {
		return "profile_busy"
	}
	return ""
}
