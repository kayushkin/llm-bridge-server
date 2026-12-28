// Package budgetroutes mounts budget-store at /budget/ on llm-bridge-server's
// mux, with the paths the standalone service had behind the prefix, and runs
// its passes in that process. It is a connected records store like
// people-store: every row has an owner, and each person keeps books of their
// own. Every route works in one owner's books — the books of whoever keeps the
// record its path names, or the caller's own (for an administrator or the
// server's own service, the books owner_principal_id names) — and another
// owner's record answers 404. The server puts the caller in the request
// context, from the credential request authorization verified, before a
// request reaches the store; who reaches each route is decided by the route
// access table (routeaccess), as for every route. The patterns are written
// out because the route classification test reads them from string literals.
// Until Enable runs every route answers 503 budget_store_off.
package budgetroutes

import (
	"errors"
	"net/http"
	"sync/atomic"

	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/budget"
	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge-server/internal/httproutes"
)

// MountPrefix is where budget-store is mounted.
const MountPrefix = "/budget"

// Module is budget-store as the server serves it: the store, for the server's
// own in-process readers, and the handler its routes answer from, rooted at /.
type Module struct {
	Store   *budget.Store
	Handler http.Handler
}

// Routes holds budget-store once it is open.
type Routes struct {
	module atomic.Pointer[Module]
}

// Enable serves budget-store from store. The server's main calls it once,
// after location-store is served (trip matching reads its journeys) and
// before the server listens.
func (routes *Routes) Enable(store *budget.Store) error {
	if store == nil {
		return errors.New("budget-store: the store is required")
	}
	mux := http.NewServeMux()
	budget.RegisterHandlers(mux, store)
	routes.module.Store(&Module{Store: store, Handler: mux})
	return nil
}

// Module is budget-store once Enable has run, or nil.
func (routes *Routes) Module() *Module { return routes.module.Load() }

// handler answers budget-store's routes rooted at /, or 503 budget_store_off
// while it is not open.
func (routes *Routes) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		module := routes.module.Load()
		if module == nil {
			httpjson.WriteJSONError(w, http.StatusServiceUnavailable, "budget_store_off", "budget-store is not open on this server: EnableBudget was never called")
			return
		}
		module.Handler.ServeHTTP(w, r)
	})
}

// Mount registers every budget-store route on mux. asCaller wraps the
// store's handler, rooted at /, in the server's connected records route: it
// puts the verified caller in the request context, strips every credential
// header and the mount prefix, and answers 503 while the connected records
// stores are not open.
func (routes *Routes) Mount(mux httproutes.Mux, asCaller func(http.Handler) http.HandlerFunc) {
	budget := asCaller(routes.handler())
	mux.HandleFunc("GET /budget/health", budget)
	mux.HandleFunc("GET /budget/vocabulary", budget)
	mux.HandleFunc("GET /budget/institutions", budget)
	mux.HandleFunc("POST /budget/institutions", budget)
	mux.HandleFunc("GET /budget/accounts", budget)
	mux.HandleFunc("POST /budget/accounts", budget)
	mux.HandleFunc("GET /budget/accounts/{id}", budget)
	mux.HandleFunc("PATCH /budget/accounts/{id}", budget)
	mux.HandleFunc("POST /budget/accounts/{id}/description-markers", budget)
	mux.HandleFunc("DELETE /budget/accounts/{id}/description-markers/{marker_id}", budget)
	mux.HandleFunc("GET /budget/accounts/{id}/loan-schedule", budget)
	mux.HandleFunc("POST /budget/accounts/{id}/loan-schedule/apply", budget)
	mux.HandleFunc("GET /budget/accounts/{id}/loan-payment-facts", budget)
	mux.HandleFunc("POST /budget/accounts/{id}/loan-payment-facts", budget)
	mux.HandleFunc("POST /budget/accounts/{id}/opening-balance", budget)
	mux.HandleFunc("GET /budget/balance-assertions", budget)
	mux.HandleFunc("POST /budget/balance-assertions", budget)
	mux.HandleFunc("GET /budget/categories", budget)
	mux.HandleFunc("POST /budget/categories", budget)
	mux.HandleFunc("GET /budget/categories/{id}", budget)
	mux.HandleFunc("GET /budget/payees/{id}", budget)
	mux.HandleFunc("PATCH /budget/payees/{id}", budget)
	mux.HandleFunc("GET /budget/payees", budget)
	mux.HandleFunc("POST /budget/payees", budget)
	mux.HandleFunc("POST /budget/payees/apply-rules", budget)
	mux.HandleFunc("GET /budget/transactions", budget)
	mux.HandleFunc("POST /budget/transactions", budget)
	mux.HandleFunc("GET /budget/transactions/{id}", budget)
	mux.HandleFunc("PATCH /budget/transactions/{id}", budget)
	mux.HandleFunc("PUT /budget/transactions/{id}/categories", budget)
	mux.HandleFunc("POST /budget/transactions/{id}/undo-transfer-without-partner", budget)
	mux.HandleFunc("POST /budget/transactions/{id}/move-to-account", budget)
	mux.HandleFunc("POST /budget/transfers/match", budget)
	mux.HandleFunc("GET /budget/import-batches", budget)
	mux.HandleFunc("POST /budget/import-batches", budget)
	mux.HandleFunc("GET /budget/import-batches/{id}", budget)
	mux.HandleFunc("POST /budget/import-batches/{id}/undo", budget)
	mux.HandleFunc("GET /budget/reports/spending", budget)
	mux.HandleFunc("GET /budget/reports/monthly", budget)
	mux.HandleFunc("GET /budget/reports/by-account", budget)
	mux.HandleFunc("GET /budget/budget", budget)
	mux.HandleFunc("PUT /budget/budget-assignments", budget)
	mux.HandleFunc("GET /budget/category-paths", budget)
	mux.HandleFunc("GET /budget/category-suggestions/candidates", budget)
	mux.HandleFunc("GET /budget/category-suggestions/recheck-candidates", budget)
	mux.HandleFunc("GET /budget/category-suggestions", budget)
	mux.HandleFunc("POST /budget/category-suggestions", budget)
	mux.HandleFunc("POST /budget/category-suggestions/decisions", budget)
	mux.HandleFunc("POST /budget/recurring-bills/detect", budget)
	mux.HandleFunc("GET /budget/recurring-bills", budget)
	mux.HandleFunc("POST /budget/recurring-bills", budget)
	mux.HandleFunc("GET /budget/recurring-bills/totals", budget)
	mux.HandleFunc("GET /budget/recurring-bills/{id}", budget)
	mux.HandleFunc("PATCH /budget/recurring-bills/{id}", budget)
	mux.HandleFunc("GET /budget/trips/totals", budget)
	mux.HandleFunc("GET /budget/trips/{trip_ref}/transactions", budget)
	mux.HandleFunc("POST /budget/trips/{trip_ref}/suggest", budget)
	mux.HandleFunc("PUT /budget/trips/{trip_ref}/transactions/{transaction_id}", budget)
	mux.HandleFunc("POST /budget/marketplace-orders", budget)
	mux.HandleFunc("GET /budget/marketplace-orders", budget)
	mux.HandleFunc("POST /budget/marketplace-orders/match-transactions", budget)
	mux.HandleFunc("GET /budget/marketplace-orders/{id}", budget)
	mux.HandleFunc("GET /budget/marketplace-order-lines/{id}", budget)
	mux.HandleFunc("PATCH /budget/marketplace-order-lines/{id}", budget)
	mux.HandleFunc("GET /budget/interests", budget)
	mux.HandleFunc("POST /budget/interests", budget)
	mux.HandleFunc("POST /budget/interests/match", budget)
	mux.HandleFunc("GET /budget/interests/{id}", budget)
	mux.HandleFunc("POST /budget/interests/{id}/rules", budget)
	mux.HandleFunc("POST /budget/interests/{id}/history-sources", budget)
	mux.HandleFunc("GET /budget/interests/{id}/transactions", budget)
	mux.HandleFunc("PUT /budget/interests/{id}/transactions/{transaction_id}", budget)
	mux.HandleFunc("POST /budget/plaid/link-token", budget)
	mux.HandleFunc("GET /budget/plaid/items", budget)
	mux.HandleFunc("POST /budget/plaid/items", budget)
	mux.HandleFunc("PUT /budget/plaid/accounts/{plaid_account_id}", budget)
	mux.HandleFunc("POST /budget/plaid/sync", budget)
	mux.HandleFunc("GET /budget/links", budget)
	mux.HandleFunc("POST /budget/links", budget)
}
