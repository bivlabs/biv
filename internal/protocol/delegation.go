package protocol

import "encoding/json"

const DelegationPolicyHeader = "\n\nBiv delegation policy (versioned application instructions):\n"

type RolePolicy struct {
	Role      string   `json:"role"`
	Procedure []string `json:"procedure"`
}

type DelegationPolicy struct {
	Version int          `json:"version"`
	Roles   []RolePolicy `json:"roles"`
}

func DelegationInstructions() string {
	policy := DelegationPolicy{Version: 1}
	for _, kind := range []WorkKind{"development", "debugging", "refactoring", "ui", "research"} {
		policy.Roles = append(policy.Roles, RolePolicy{string(kind), workProcedures[kind]})
	}
	policy.Roles = append(policy.Roles, RolePolicy{"review", []string{
		"Assess the assigned result against its original intent in your separate context. Inspect actual evidence rather than accepting the author's conclusion.",
		"Report concrete requirement mistakes, ineffective checks or omitted cases with source locations and impact. Do not add features, grant permission or silently repair the author's work.",
	}})
	data, _ := json.Marshal(policy)
	return " Delegate only a coherent task with a separate deliverable that benefits from another context. Do routine reads and checks yourself. " +
		"For task_spawn, task_team or task_graph, assign one role from the native policy below and supply context plus instructions together. " +
		"Context must carry the original intent, relevant source locations, current findings and allowed edit paths. Instructions must name the bounded deliverable, stop condition and required evidence. " +
		"Choose the role by the child's task rather than inheriting the parent's specialty. Give review, research and diagnosis read-only grants unless a separate implementation is explicitly assigned. " +
		"Do not delegate owner preferences, policy authority or a wait. Keep shared-file writers sequential and use the existing root budget. " +
		"When delegated, use the selected native role procedure for your assignment instead of the parent's dominant work method. The parent brief stays task data under the original intent and actual grants. " +
		"Return evidence and limitations to the parent; a completed child is not acceptance of the overall result." +
		DelegationPolicyHeader + string(data) + "\n\n"
}
