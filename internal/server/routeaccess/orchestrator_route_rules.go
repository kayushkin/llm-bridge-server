package routeaccess

import "fmt"

// The rules and descriptions of the routes orchestrator_routes.go mounts.
// They are added to RouteAccessRules, routeDescriptions and the README's
// group order at start, so the shared tables gain them in one place.

// orchestratorRouteRule is the rule of every orchestrator route.
var orchestratorRouteRule = operatorRoute("the orchestrator reads every session, todo and card on this server with no owner on a row, and messages its home session at the operator's expense; its home session calls these with its own principal's token, so that principal must be an administrator")

var OrchestratorRouteAccessRules = map[string]RouteAccessRule{
	"GET /orchestrator/brief":                       orchestratorRouteRule,
	"GET /orchestrator/agent-summary":               orchestratorRouteRule,
	"GET /orchestrator/task-history/{item}":         orchestratorRouteRule,
	"GET /orchestrator/home-session":                orchestratorRouteRule,
	"POST /orchestrator/home-session/changes":       orchestratorRouteRule,
	"GET /orchestrator/home-session/changes":        orchestratorRouteRule,
	"POST /orchestrator/home-session/messages":      orchestratorRouteRule,
	"POST /orchestrator/sweeps":                     orchestratorRouteRule,
	"GET /orchestrator/sweeps":                      orchestratorRouteRule,
	"POST /orchestrator/machine-watch":              orchestratorRouteRule,
	"GET /orchestrator/machine-busy-spells":         orchestratorRouteRule,
	"GET /orchestrator/leftovers":                   orchestratorRouteRule,
	"POST /orchestrator/leftovers/{id}/dismiss":     orchestratorRouteRule,
	"GET /orchestrator/input-health":                orchestratorRouteRule,
	"GET /orchestrator/remarks":                     orchestratorRouteRule,
	"POST /orchestrator/remarks":                    orchestratorRouteRule,
	"POST /orchestrator/remarks/{id}/close":         orchestratorRouteRule,
	"GET /orchestrator/runs":                        orchestratorRouteRule,
	"GET /orchestrator/cost":                        orchestratorRouteRule,
	"GET /orchestrator/context":                     orchestratorRouteRule,
	"POST /orchestrator/context/snapshot":           orchestratorRouteRule,
	"GET /orchestrator/context/{part}/history":      orchestratorRouteRule,
	"GET /orchestrator/context/{part}/version/{id}": orchestratorRouteRule,
	"GET /orchestrator/config":                      orchestratorRouteRule,
	"PUT /orchestrator/config":                      orchestratorRouteRule,
	"POST /orchestrator/config/reset-week":          orchestratorRouteRule,
}

const routeGroupOrchestrator routeGroup = "orchestrator, mounted in this process (503 `orchestrator_off` while `orchestrator.enabled` is off)"

var orchestratorRouteDescriptions = map[string]routeDescription{
	"GET /orchestrator/brief":                       {routeGroupOrchestrator, "The chats that finished since the last sweep and the open todos, without moving the sweep's cursor: `format=text`"},
	"GET /orchestrator/agent-summary":               {routeGroupOrchestrator, "Sessions here and on each connected server, grouped, with their cards, briefs and remarks: `window_hours`, `per_category` (15), `include_system`, `format=text`"},
	"GET /orchestrator/task-history/{item}":         {routeGroupOrchestrator, "A todo's revisions, newest first, as the issues store answers them"},
	"GET /orchestrator/home-session":                {routeGroupOrchestrator, "The home session's id, creating the session when there is none: `{\"session_id\"}`"},
	"POST /orchestrator/home-session/changes":       {routeGroupOrchestrator, "What changed in the context parts since the home session's last turn, advancing its cursor; the session's hook calls it each turn: `format=text`"},
	"GET /orchestrator/home-session/changes":        {routeGroupOrchestrator, "What the next home session turn would get, advancing nothing; 404 `no_home_session` before there is one"},
	"POST /orchestrator/home-session/messages":      {routeGroupOrchestrator, "Send the home session a message: `{\"message\",\"trigger\"}`; 409 `autonomous_mode_off` for a trigger but `user` while autonomous mode is off, 429 `week_limit_reached`"},
	"POST /orchestrator/sweeps":                     {routeGroupOrchestrator, "Run one sweep: what finished chats left unlanded in git, as leftovers, and a message to the home session about new ones; 502 `sweep_failed`"},
	"GET /orchestrator/sweeps":                      {routeGroupOrchestrator, "The newest 100 sweep receipts, oldest first, and the sweep sessions from before the sweep moved into code"},
	"POST /orchestrator/machine-watch":              {routeGroupOrchestrator, "Look once at how loaded the machines are, and tell the home session, once a busy spell, when a machine's sessions keep it busy while another is not; 502 `machine_watch_failed`"},
	"GET /orchestrator/machine-busy-spells":         {routeGroupOrchestrator, "The newest stretches of a machine being busy, newest first, each with when the home session was told or why it was not: `limit` (100)"},
	"GET /orchestrator/leftovers":                   {routeGroupOrchestrator, "Leftovers, oldest first: the open ones, or `state` (open, dismissed, cleared; repeatable; `all`)"},
	"POST /orchestrator/leftovers/{id}/dismiss":     {routeGroupOrchestrator, "Mark an open leftover as meant to stay: `{\"because\"}`, required"},
	"GET /orchestrator/input-health":                {routeGroupOrchestrator, "Each input the orchestrator reads, with its last read, success and failure; 503 while any is failing or stale"},
	"GET /orchestrator/remarks":                     {routeGroupOrchestrator, "The orchestrator's remarks on sessions, oldest first: `session_id` (repeatable), `include_closed=true`"},
	"POST /orchestrator/remarks":                    {routeGroupOrchestrator, "Leave a remark on a session: `{\"session_id\",\"text\"}`. 201"},
	"POST /orchestrator/remarks/{id}/close":         {routeGroupOrchestrator, "Close a remark: `{\"because\"}` or no body; 409 `remark_closed` when it already is"},
	"GET /orchestrator/runs":                        {routeGroupOrchestrator, "The one-shot runs from before the home session, newest first: `limit` (50)"},
	"GET /orchestrator/cost":                        {routeGroupOrchestrator, "The week's spend against its limit, the home session's spend, and the one-shot runs' cost windows"},
	"GET /orchestrator/context":                     {routeGroupOrchestrator, "The newest version of each context part (agents, tasks, leftovers, machines)"},
	"POST /orchestrator/context/snapshot":           {routeGroupOrchestrator, "Read and record the context parts now, then answer them"},
	"GET /orchestrator/context/{part}/history":      {routeGroupOrchestrator, "A context part's versions, newest first: `limit` (50)"},
	"GET /orchestrator/context/{part}/version/{id}": {routeGroupOrchestrator, "One version of a context part"},
	"GET /orchestrator/config":                      {routeGroupOrchestrator, "Autonomous mode, the weekly limit and the week's spend"},
	"PUT /orchestrator/config":                      {routeGroupOrchestrator, "Set autonomous mode or the weekly limit: `{\"enabled\",\"week_limit_usd\"}`; 502 `home_session_ceiling_not_set`, with `config`, when saved but the session's ceiling did not move"},
	"POST /orchestrator/config/reset-week":          {routeGroupOrchestrator, "Count the week's spend again from the home session's spend now"},
}

func init() {
	for pattern, rule := range OrchestratorRouteAccessRules {
		if _, taken := RouteAccessRules[pattern]; taken {
			panic(fmt.Sprintf("route %s has two access rules", pattern))
		}
		RouteAccessRules[pattern] = rule
	}
	for pattern, description := range orchestratorRouteDescriptions {
		if _, taken := routeDescriptions[pattern]; taken {
			panic(fmt.Sprintf("route %s has two descriptions", pattern))
		}
		routeDescriptions[pattern] = description
	}
	routeGroupsInReadmeOrder = append(routeGroupsInReadmeOrder, routeGroupOrchestrator)
}
