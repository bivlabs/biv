package protocol

const ThreadRouteMethod = "thread/route"

const (
	RoutePlanAuto    = "auto"
	RoutePlanChatGPT = "chatgpt"
	RoutePlanClaude  = "claude"
)

const (
	RouteChanged         = "changed"
	RouteUnchanged       = "unchanged"
	RouteRefused         = "refused"
	RouteSignInNeeded    = "sign_in_needed"
	RoutePlanStopped     = "plan_stopped"
	RouteUnavailableHere = "unavailable_here"
)

type ThreadRouteParams struct {
	RequestKey string   `json:"request_key,omitempty"`
	Thread     ThreadID `json:"thread"`
	Plan       string   `json:"plan,omitempty" wirevalues:"[\"auto\",\"chatgpt\",\"claude\"]"`
}

type ThreadRouteResult struct {
	Plan   string `json:"plan" wirevalues:"[\"auto\",\"chatgpt\",\"claude\"]"`
	Result string `json:"result,omitempty" wirevalues:"[\"changed\",\"unchanged\",\"refused\"]"`
	Reason string `json:"reason,omitempty" wirevalues:"[\"sign_in_needed\",\"plan_stopped\",\"unavailable_here\",\"not_on_routes\",\"no_known_model\"]"`
}
