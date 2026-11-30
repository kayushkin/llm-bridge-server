package server

import (
	"net/http"

	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge-server/postgresstorage"
)

// handleDatabasePools serves GET /database/pools: every Postgres pool this
// process holds, by module, with its bound and how many connections it has
// open now, and the sum of the bounds, which Postgres's max_connections must
// exceed (with room for psql, the dumps and anything else that connects).
func (s *Server) handleDatabasePools(w http.ResponseWriter, r *http.Request) {
	httpjson.WriteJSON(w, postgresstorage.Pools())
}
