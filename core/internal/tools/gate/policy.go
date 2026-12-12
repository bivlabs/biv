package gate

import "github.com/bivlabs/biv/core/internal/tools"

type Policy struct {
	ApprovalPolicy string
	Unattended     bool
	DeclaredRoot   bool
	Child          bool
	AgentClient    bool
	AllowWrite     bool
	AllowExec      bool
}

func (p Policy) decide(effect bool, assessment tools.Assessment) (handling string, danger *tools.Danger) {
	if d := assessment.Danger(); d != nil && tools.OwnerOnly(d.Class) {
		if p.Unattended || p.AgentClient {
			return "refuse", d
		}
		return "ask", d
	}
	switch p.ApprovalPolicy {
	case "guarded":
		if d := assessment.Danger(); d != nil {
			if p.Unattended || p.AgentClient {
				return "refuse", d
			}
			return "ask", d
		}
	case "ask":
		if d := assessment.Danger(); d != nil && d.Class == "mcp_destructive" {
			return "ask", d
		}
		if effect {
			return "ask", nil
		}
	}
	return "run", nil
}
