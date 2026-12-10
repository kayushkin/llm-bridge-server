package server

// budget-store, moved in from the standalone service: its routes, its
// passes and the module it serves from are budgetroutes'. This server hands
// it the connected records route that puts the verified caller in each
// request's context, its settings, and location-store for trip matching.

import (
	"context"
	"net/http"

	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/budget"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/budget/budgetroutes"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/locations"
)

// EnableBudget serves budget-store from store. main calls it once,
// after EnablePhotosAndLocations (trip matching reads location-store's
// journeys) and before the server listens. Until then its routes answer 503.
func (s *Server) EnableBudget(store *budget.Store) error {
	return s.budgetRoutes.Enable(store)
}

// StartBudgetStorePasses checks the pass settings and, when any pass is on,
// runs rounds until ctx ends, and from then on refuses turning on a pass
// whose settings the next start would refuse. main calls it after
// EnableBudget.
func (s *Server) StartBudgetStorePasses(ctx context.Context) error {
	dependencies := budgetroutes.PassDependencies{Settings: s.settings, Locations: s.locationStoreIfServed}
	if err := s.budgetRoutes.StartPasses(ctx, dependencies); err != nil {
		return err
	}
	return s.budgetRoutes.CheckPassSwitches(dependencies)
}

// locationStoreIfServed is location-store, or nil while this server does not
// serve it.
func (s *Server) locationStoreIfServed() *locations.Store {
	stores := s.photosAndLocations.Load()
	if stores == nil {
		return nil
	}
	return stores.locations
}

// registerBudgetStoreRoutes mounts budget-store behind the connected records
// route.
func (s *Server) registerBudgetStoreRoutes() {
	s.budgetRoutes.Mount(s.mux, func(handler http.Handler) http.HandlerFunc {
		return s.connectedRecordsRoute(budgetroutes.MountPrefix, "budget-store", "budget_store_off",
			func(*connectedRecordsStores) http.Handler { return handler }, false)
	})
}
