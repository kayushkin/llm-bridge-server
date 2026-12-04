package api

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/db"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
)

// ============================ Support duty ============================
//
//	/boards/:id/duty                  — GET  who is on duty, and the settings
//	/boards/:id/duty/settings         — PUT  (If-Match: "duty-settings-<revision>")
//	/boards/:id/duty/claims           — POST the calling person goes on duty
//	/duty-claims/:id/heartbeat        — POST the person on duty, still here
//	/duty-claims/:id/release          — POST the person, or an administrator
//
// A claim is a person saying so. It is never made from a browser tab being
// open, from an agent being able to run, or from declared working hours.
// Whether a claim still counts is worked out each time it is read, from its
// last heartbeat and the board's heartbeat time in force at that moment, and
// from who the person is and what they may do now. So a shorter heartbeat
// time, a revoked grant or a disabled person takes effect on the next read,
// and nothing has to sweep the table for that to be true.

const dutySettingsEntityTagPrefix = "duty-settings-"

// decodedStrictJSON reads a request body with decodeStrictJSON and answers
// 400 itself when it cannot: a misspelled field must not read as an absent
// one.
func decodedStrictJSON(w http.ResponseWriter, r *http.Request, into any) bool {
	if err := decodeStrictJSON(r, into); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return false
	}
	return true
}

func (a *API) boardDutyRoutes(w http.ResponseWriter, r *http.Request, boardID string, rest []string) {
	if !a.requireSupportRouting(w) {
		return
	}
	if _, err := a.store.GetBoard(boardID); err != nil {
		mapDBErr(w, err)
		return
	}
	switch {
	case len(rest) == 0:
		a.boardDuty(w, r, boardID)
	case len(rest) == 1 && rest[0] == "settings":
		a.setBoardDutySettings(w, r, boardID)
	case len(rest) == 1 && rest[0] == "claims":
		a.claimBoardDuty(w, r, boardID)
	default:
		writeError(w, http.StatusNotFound, "not found")
	}
}

// dutyClaimView derives what a claim amounts to at the moment at.
func (a *API) dutyClaimView(claim model.DutyClaim, settings *model.DutySettings, at time.Time) (model.DutyClaimView, error) {
	view := model.DutyClaimView{DutyClaim: claim}
	if claim.EndedAt != nil {
		view.State = model.DutyClaimEnded
		return view, nil
	}
	if settings == nil || !settings.Enabled {
		view.State, view.NotOnDutyReason = model.DutyClaimIneligible, model.RoutingExcludedDutyNotEnabled
		return view, nil
	}
	expiresAt := claim.ExpiresAt(settings.HeartbeatTTLSeconds)
	view.ExpiresAt = &expiresAt
	if claim.ExpiredAt(at, settings.HeartbeatTTLSeconds) {
		view.State, view.NotOnDutyReason = model.DutyClaimExpired, model.RoutingExcludedDutyExpired
		return view, nil
	}
	reason, err := a.exclusionFromBoard(claim.PrincipalID, claim.BoardID)
	if err != nil {
		return view, err
	}
	if reason != "" {
		view.State, view.NotOnDutyReason = model.DutyClaimIneligible, reason
		return view, nil
	}
	view.State = model.DutyClaimOnDuty
	return view, nil
}

func dutySettingsRevisionOf(settings *model.DutySettings) int64 {
	if settings == nil {
		return 0
	}
	return settings.Revision
}

func (a *API) boardDuty(w http.ResponseWriter, r *http.Request, boardID string) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	settings, err := a.store.DutySettingsOfBoard(boardID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	claims, err := a.store.OpenDutyClaimsOfBoard(boardID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if r.URL.Query().Get("include_ended") == "true" {
		limit, ok := routingPageLimit(w, r)
		if !ok {
			return
		}
		ended, err := a.store.EndedDutyClaimsOfBoard(boardID, limit)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		claims = append(claims, ended...)
	}
	at := a.clock()
	duty := model.BoardDuty{BoardID: boardID, Settings: settings, EvaluatedAt: at.UTC(), Claims: []model.DutyClaimView{}}
	for _, claim := range claims {
		view, err := a.dutyClaimView(claim, settings, at)
		if err != nil {
			writeError(w, http.StatusBadGateway, "who is on duty is unknown: "+err.Error())
			return
		}
		duty.Claims = append(duty.Claims, view)
	}
	w.Header().Set("ETag", entityTag(dutySettingsEntityTagPrefix, dutySettingsRevisionOf(settings)))
	writeJSON(w, http.StatusOK, duty)
}

func (a *API) setBoardDutySettings(w http.ResponseWriter, r *http.Request, boardID string) {
	if r.Method != http.MethodPut {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	expectedRevision, ok := revisionFromIfMatch(w, r, dutySettingsEntityTagPrefix)
	if !ok {
		return
	}
	var request model.SetDutySettingsRequest
	if !decodedStrictJSON(w, r, &request) {
		return
	}
	if err := request.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	settings, err := a.store.SetDutySettings(boardID, expectedRevision, *request.Enabled, *request.HeartbeatTTLSeconds, routingActor(r), a.clock())
	if errors.Is(err, db.ErrDutySettingsChanged) {
		writeError(w, http.StatusPreconditionFailed, err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// A longer heartbeat time, or duty switched on, can put people back on
	// duty, so the cards waiting for someone are looked at again.
	if settings.Enabled {
		a.wakeRoutingHolds(boardID, dutySettingsEntityTagPrefix+strconv.FormatInt(settings.Revision, 10), routingActor(r))
	}
	w.Header().Set("ETag", entityTag(dutySettingsEntityTagPrefix, settings.Revision))
	writeJSON(w, http.StatusOK, settings)
}

func (a *API) claimBoardDuty(w http.ResponseWriter, r *http.Request, boardID string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	personID := a.personActingUnderTheirOwnSignIn(w, r, "a person goes on duty themselves, under their own sign-in")
	if personID == "" {
		return
	}
	reason, err := a.exclusionFromBoard(personID, boardID)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if reason != "" {
		writeCoded(w, http.StatusForbidden, string(reason), fmt.Sprintf("%s may not take this board's cards: %s", personID, reason))
		return
	}
	at := a.clock()
	claimed, err := a.store.ClaimDuty(boardID, personID, at)
	if errors.Is(err, db.ErrDutyNotEnabled) {
		writeCoded(w, http.StatusConflict, string(model.RoutingExcludedDutyNotEnabled), err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	settings, err := a.store.DutySettingsOfBoard(boardID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	view, err := a.dutyClaimView(claimed.Claim, settings, at)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if !claimed.Created {
		writeJSON(w, http.StatusOK, view)
		return
	}
	// Someone new is on duty, so the cards waiting for someone are looked at
	// again. The claim stands whatever that finds.
	a.wakeRoutingHolds(boardID, claimed.Claim.ID, personID)
	writeJSON(w, http.StatusCreated, view)
}

func (a *API) dutyClaimByID(w http.ResponseWriter, r *http.Request) {
	if !a.requireSupportRouting(w) {
		return
	}
	parts := splitPathAfter(r.URL.Path, "/duty-claims/")
	if len(parts) != 2 || parts[0] == "" {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	claim, err := a.store.GetDutyClaim(parts[0])
	if err != nil {
		mapDBErr(w, err)
		return
	}
	switch parts[1] {
	case "heartbeat":
		a.heartbeatDutyClaim(w, r, claim)
	case "release":
		a.releaseDutyClaim(w, r, claim)
	default:
		writeError(w, http.StatusNotFound, "not found")
	}
}

// writeDutyClaim answers a claim as it stands now. A claim that has ended is
// 409 for a heartbeat, so a client that kept beating learns it is off duty.
func (a *API) writeDutyClaim(w http.ResponseWriter, claim *model.DutyClaim, endedStatus int) {
	at := a.clock()
	settings, err := a.store.DutySettingsOfBoard(claim.BoardID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	view, err := a.dutyClaimView(*claim, settings, at)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if claim.EndedAt != nil && endedStatus != http.StatusOK {
		writeJSON(w, endedStatus, map[string]any{
			"code": "duty_claim_ended", "error": fmt.Sprintf("%s ended (%s); claim duty again to go back on", claim.ID, claim.EndReason), "claim": view,
		})
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (a *API) heartbeatDutyClaim(w http.ResponseWriter, r *http.Request, claim *model.DutyClaim) {
	personID := a.personActingUnderTheirOwnSignIn(w, r, "a duty heartbeat is sent by the person on duty, under their own sign-in")
	if personID == "" {
		return
	}
	if claim.PrincipalID != personID {
		writeError(w, http.StatusForbidden, "only the person on duty sends its heartbeat")
		return
	}
	at := a.clock()
	if claim.EndedAt == nil {
		// The gate let the caller in on can_view. Being on duty needs more,
		// and it is checked on every beat, so duty ends with the grant.
		reason, err := a.exclusionFromBoard(personID, claim.BoardID)
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		if reason != "" {
			ended, _, err := a.store.EndDutyClaim(claim.ID, model.DutyClaimEndRevoked, "", at)
			if err != nil {
				writeError(w, http.StatusInternalServerError, err.Error())
				return
			}
			a.writeDutyClaim(w, ended, http.StatusConflict)
			return
		}
	}
	beaten, err := a.store.HeartbeatDutyClaim(claim.ID, at)
	if err != nil {
		mapDBErr(w, err)
		return
	}
	a.writeDutyClaim(w, beaten, http.StatusConflict)
}

func (a *API) releaseDutyClaim(w http.ResponseWriter, r *http.Request, claim *model.DutyClaim) {
	// The person on duty ends their own claim; so may whoever administers
	// the board. A nil access is the internal service or an administrator.
	access := principalBoardAccessFrom(r)
	if access != nil && access.PrincipalID != claim.PrincipalID && access.LevelOn(claim.BoardID) < BoardAccessAdminister {
		writeError(w, http.StatusForbidden, "a claim is released by the person on duty or by an administrator of the board")
		return
	}
	released, _, err := a.store.EndDutyClaim(claim.ID, model.DutyClaimEndReleased, routingActor(r), a.clock())
	if err != nil {
		mapDBErr(w, err)
		return
	}
	a.writeDutyClaim(w, released, http.StatusOK)
}
