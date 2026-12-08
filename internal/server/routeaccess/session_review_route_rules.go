package routeaccess

import "fmt"

// The rules and descriptions of the routes session_review_routes.go mounts.
// They are added to RouteAccessRules, routeDescriptions and the README's
// group order at start, so the shared tables gain them in one place.

// sessionReviewRouteRule is the rule of every session review route.
var sessionReviewRouteRule = operatorRoute("the session review judges every chat on this server with no owner on a row, its findings describe what went wrong in them, and a run spends an organization's operation budget; accepting or dismissing a proposal further takes a person under their own sign-in")

var SessionReviewRouteAccessRules = map[string]RouteAccessRule{
	"GET /session-review/vocabulary":              sessionReviewRouteRule,
	"GET /session-review/turn-reviews":            sessionReviewRouteRule,
	"GET /session-review/turn-reviews/{id}":       sessionReviewRouteRule,
	"POST /session-review/runs":                   sessionReviewRouteRule,
	"GET /session-review/runs":                    sessionReviewRouteRule,
	"GET /session-review/runs/{id}":               sessionReviewRouteRule,
	"GET /session-review/proposals":               sessionReviewRouteRule,
	"GET /session-review/proposals/{id}":          sessionReviewRouteRule,
	"POST /session-review/proposals/{id}/accept":  sessionReviewRouteRule,
	"POST /session-review/proposals/{id}/dismiss": sessionReviewRouteRule,
	"POST /session-review/proposals/{id}/applied": sessionReviewRouteRule,
}

const routeGroupSessionReview routeGroup = "session review, mounted in this process"

var sessionReviewRouteDescriptions = map[string]routeDescription{
	"GET /session-review/vocabulary":              {routeGroupSessionReview, "The failure kinds a turn review judges by and the fix kinds a proposal may make"},
	"GET /session-review/turn-reviews":            {routeGroupSessionReview, "Turn reviews with their findings, newest first, after settling those whose operation ended: `session_id`, `state`, `limit`"},
	"GET /session-review/turn-reviews/{id}":       {routeGroupSessionReview, "One turn review with its findings, settled first"},
	"POST /session-review/runs":                   {routeGroupSessionReview, "Group the findings of the last `window_days` (default 28) by failure kind and draft a proposal for each kind in enough chats. 201"},
	"GET /session-review/runs":                    {routeGroupSessionReview, "The newest review runs with their groups: `limit`"},
	"GET /session-review/runs/{id}":               {routeGroupSessionReview, "One review run with each group's findings"},
	"GET /session-review/proposals":               {routeGroupSessionReview, "Change proposals, newest first, drafts settled and applied ones with their later check: `state`, `failure_kind`, `limit`"},
	"GET /session-review/proposals/{id}":          {routeGroupSessionReview, "One change proposal, with its later check once applied"},
	"POST /session-review/proposals/{id}/accept":  {routeGroupSessionReview, "A person accepts a proposed change: `{\"note\"}`. 403 `person_required` for anyone else"},
	"POST /session-review/proposals/{id}/dismiss": {routeGroupSessionReview, "A person dismisses a proposal: `{\"reason\"}`, required. 403 `person_required` for anyone else"},
	"POST /session-review/proposals/{id}/applied": {routeGroupSessionReview, "Record the change made for an accepted proposal: `{\"change_ref\",\"applied_at\"}`; it starts the later check"},
}

func init() {
	for pattern, rule := range SessionReviewRouteAccessRules {
		if _, taken := RouteAccessRules[pattern]; taken {
			panic(fmt.Sprintf("route %s has two access rules", pattern))
		}
		RouteAccessRules[pattern] = rule
	}
	for pattern, description := range sessionReviewRouteDescriptions {
		if _, taken := routeDescriptions[pattern]; taken {
			panic(fmt.Sprintf("route %s has two descriptions", pattern))
		}
		routeDescriptions[pattern] = description
	}
	routeGroupsInReadmeOrder = append(routeGroupsInReadmeOrder, routeGroupSessionReview)
}
