package routeaccess

import "fmt"

// The rule and description of the route that names the principal a
// background work task acts as (internal/automation/backgroundwork/
// workerprograms). They are added to RouteAccessRules and routeDescriptions
// at start; the group is automation's.

var backgroundWorkTaskPrincipalRouteAccessRules = map[string]RouteAccessRule{
	"PUT /background-work/tasks/{key}/principal": operatorRoute("a task's principal is the identity its program acts as on every route, and the record names the administrator who chose it"),
}

var backgroundWorkTaskPrincipalRouteDescriptions = map[string]routeDescription{
	"PUT /background-work/tasks/{key}/principal": {routeGroupBackgroundWork, "The service principal a worker program's task acts as from its next run: `{\"principal_id\"}`, a service holding tokens and not disabled. Records the administrator and revokes the token held for the former one"},
}

func init() {
	for pattern, rule := range backgroundWorkTaskPrincipalRouteAccessRules {
		if _, taken := RouteAccessRules[pattern]; taken {
			panic(fmt.Sprintf("route %s has two access rules", pattern))
		}
		RouteAccessRules[pattern] = rule
	}
	for pattern, description := range backgroundWorkTaskPrincipalRouteDescriptions {
		if _, taken := routeDescriptions[pattern]; taken {
			panic(fmt.Sprintf("route %s has two descriptions", pattern))
		}
		routeDescriptions[pattern] = description
	}
}
