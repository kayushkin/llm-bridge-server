package routeaccess

import "fmt"

// The rules and descriptions of the routes agents_registry_routes.go mounts.
// They are kept here and added to RouteAccessRules, routeDescriptions and the
// README's group order at start, so the shared tables gain them in one place.
// agent-store's own routes keep their rules in
// request_authorization.go, where they were before the move.

// modelStoreRouteRule is the rule of every model-store route.
var modelStoreRouteRule = operatorRoute("model-store is one registry with no owner on a row: a role or a toggle written here moves the model of every session and background call on this server")

// agentStoreRunnerSeedRouteRule is the rule of agent-store's seed routes for
// runners.
var agentStoreRunnerSeedRouteRule = runnerRoute("agent-store seed route for runners; the handler authenticates the runner's bearer token")

var agentsRegistryRouteAccessRules = map[string]RouteAccessRule{
	"GET /models/api/models":              modelStoreRouteRule,
	"POST /models/api/models/toggle":      modelStoreRouteRule,
	"POST /models/api/models/cost":        modelStoreRouteRule,
	"POST /models/api/models/priority":    modelStoreRouteRule,
	"POST /models/api/models/short-name":  modelStoreRouteRule,
	"POST /models/api/sync":               modelStoreRouteRule,
	"GET /models/api/roles":               modelStoreRouteRule,
	"POST /models/api/roles":              modelStoreRouteRule,
	"GET /models/api/roles/{role}":        modelStoreRouteRule,
	"GET /models/api/roles/{role}/models": modelStoreRouteRule,
	"GET /models/api/health":              modelStoreRouteRule,
	"GET /models/api/credentials":         modelStoreRouteRule,
	"POST /models/api/credentials/toggle": modelStoreRouteRule,
	"POST /models/api/models/test":        modelStoreRouteRule,

	"GET /api/agent-store/seed/manifest":          agentStoreRunnerSeedRouteRule,
	"GET /api/agent-store/versions/{vid}/content": agentStoreRunnerSeedRouteRule,
	"POST /api/agent-store/seed/observe":          agentStoreRunnerSeedRouteRule,
	"POST /api/agent-store/seed/drift":            agentStoreRunnerSeedRouteRule,
}

const routeGroupModelStore routeGroup = "model-store, mounted in this process"

var agentsRegistryRouteDescriptions = map[string]routeDescription{
	"GET /models/api/models":              {routeGroupModelStore, "Every model with its health and aliases, by priority then id"},
	"POST /models/api/models/toggle":      {routeGroupModelStore, "Switch a model on or off: `{\"model\",\"enabled\"}`"},
	"POST /models/api/models/cost":        {routeGroupModelStore, "Set a model's list price per million tokens: `{\"model\",\"input_cost\",\"output_cost\"}`"},
	"POST /models/api/models/priority":    {routeGroupModelStore, "Set a model's place in failover, lower first: `{\"model\",\"priority\"}`"},
	"POST /models/api/models/short-name":  {routeGroupModelStore, "Set the short label a page shows for a model: `{\"model\",\"short_name\"}`"},
	"POST /models/api/sync":               {routeGroupModelStore, "Read each provider's live model list and add the new ones, keeping what a person set: `{\"providers\"}`; one result per provider, with the ids it added"},
	"GET /models/api/roles":               {routeGroupModelStore, "Each role's first model, each role's list, and the canonical roles"},
	"POST /models/api/roles":              {routeGroupModelStore, "Set a role's first model (`model`) or its whole list (`models`)"},
	"GET /models/api/roles/{role}":        {routeGroupModelStore, "A role's first model, resolved"},
	"GET /models/api/roles/{role}/models": {routeGroupModelStore, "Every model in a role's list, in the order to try them"},
	"GET /models/api/health":              {routeGroupModelStore, "`{\"ok\":true}`"},
	"GET /models/api/credentials":         {routeGroupModelStore, "410: credentials moved to auth-store, as the standalone answered"},
	"POST /models/api/credentials/toggle": {routeGroupModelStore, "410: credentials moved to auth-store, as the standalone answered"},
	"POST /models/api/models/test":        {routeGroupModelStore, "410: live model testing was removed, as the standalone answered"},

	"GET /api/agent-store/seed/manifest":          {routeGroupRunners, "A runner's agent file seed manifest"},
	"GET /api/agent-store/versions/{vid}/content": {routeGroupRunners, "A runner fetches one agent file version"},
	"POST /api/agent-store/seed/observe":          {routeGroupRunners, "A runner reports the agent file hashes it holds"},
	"POST /api/agent-store/seed/drift":            {routeGroupRunners, "A runner sends an agent file it changed"},
}

func init() {
	for pattern, rule := range agentsRegistryRouteAccessRules {
		if _, taken := RouteAccessRules[pattern]; taken {
			panic(fmt.Sprintf("route %s has two access rules", pattern))
		}
		RouteAccessRules[pattern] = rule
	}
	for pattern, description := range agentsRegistryRouteDescriptions {
		if _, taken := routeDescriptions[pattern]; taken {
			panic(fmt.Sprintf("route %s has two descriptions", pattern))
		}
		routeDescriptions[pattern] = description
	}
	routeGroupsInReadmeOrder = append(routeGroupsInReadmeOrder, routeGroupModelStore)
}
