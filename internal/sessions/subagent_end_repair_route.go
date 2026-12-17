package sessions

import (
	"encoding/json"
	"net/http"

	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
)

// subagentEndRepairRequest asks for a dry run, or with write true for the
// repair itself.
type subagentEndRepairRequest struct {
	Write bool `json:"write"`
}

// HandleRepairSubagentEnds serves POST /sessions/subagent-end-repairs, the
// one-time repair of subagent rows left in error or idle although their
// parent's log says how their task ended (harness.RepairSubagentEndsFromParentLogs).
// {"write": false} lists what it would change and writes nothing; read that
// list before sending {"write": true}. Either way the answer is every row read
// and the decision on it.
func (s *Service) HandleRepairSubagentEnds(w http.ResponseWriter, r *http.Request) {
	var request subagentEndRepairRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}
	report, err := s.Harness.RepairSubagentEndsFromParentLogs(request.Write)
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "subagent_end_repair_failed", err.Error())
		return
	}
	httpjson.WriteJSON(w, report)
}
