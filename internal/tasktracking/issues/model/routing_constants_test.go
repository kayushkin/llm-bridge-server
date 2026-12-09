package model

import "testing"

// The routing constants below are written as strings so tygo can render
// them; each must stay equal to the constant it mirrors.
func TestRoutingConstantsMatchTheirSources(t *testing.T) {
	pairs := []struct {
		name          string
		routing, from string
	}{
		{"RoutingStrategyLeastOpenCards", string(RoutingStrategyLeastOpenCards), string(AssignmentStrategyLeastOpenCards)},
		{"RoutingStrategyRoundRobin", string(RoutingStrategyRoundRobin), string(AssignmentStrategyRoundRobin)},
		{"RoutingHoldClosedCardLeftBoard", string(RoutingHoldClosedCardLeftBoard), string(RoutingCardLeftBoard)},
		{"RoutingHoldClosedCardFinished", string(RoutingHoldClosedCardFinished), string(RoutingCardFinished)},
	}
	for _, pair := range pairs {
		if pair.routing != pair.from {
			t.Errorf("%s is %q, but the constant it mirrors is %q", pair.name, pair.routing, pair.from)
		}
	}
}
