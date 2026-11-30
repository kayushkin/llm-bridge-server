package routeaccess

import (
	"slices"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/access/grants"
)

// Every grant a route takes is one grant-store can hold: a relation it knows,
// on a resource type that relation pairs with, naming a resource; and a rule
// outside the grant holder's class names none.
func TestEveryRequiredGrantIsOneGrantStoreCanHold(t *testing.T) {
	for pattern, rule := range RouteAccessRules {
		required := rule.RequiredGrant
		if rule.Class != RouteAdministratorOrGrantHolder {
			if required != (RequiredGrant{}) {
				t.Errorf("%s names a required grant but is not in the grant holder's class", pattern)
			}
			continue
		}
		index := slices.IndexFunc(grants.Relations, func(definition grants.RelationDefinition) bool { return definition.Name == required.Relation })
		if index < 0 {
			t.Errorf("%s requires relation %q, which grant-store does not know", pattern, required.Relation)
			continue
		}
		if !slices.Contains(grants.Relations[index].ResourceTypes, required.ResourceType) {
			t.Errorf("%s requires %s on %s, a resource type that relation does not pair with", pattern, required.Relation, required.ResourceType)
		}
		if required.ResourceID == "" || required.ResourceID == grants.AllResources {
			t.Errorf("%s requires a grant naming no one resource (%q)", pattern, required.ResourceID)
		}
		if required.ResourceType == grants.ResourceTypeMessagingCapability && !slices.Contains(grants.MessagingCapabilities, required.ResourceID) {
			t.Errorf("%s requires messaging capability %q, which is not in grants.MessagingCapabilities", pattern, required.ResourceID)
		}
	}
}
