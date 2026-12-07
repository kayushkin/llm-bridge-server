package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/boundedtext"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/grantstore"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/principalstore"
)

// Who may see and change which board.
//
// The server this store is mounted in says who is calling, in the request
// context (ContextWithCaller), from the credential it verified. Nothing a
// client sends — no header, no body field — names the caller, so there is
// nothing to strip and nothing to forge. Every request is one of two kinds:
//
//   - The internal service: the server itself, or a caller that presented the
//     server's own service token. It is unrestricted.
//   - A principal. Its board grants are read from grant-store on every request,
//     and the request is allowed, filtered or refused by them.
//
// A request with neither is 401.
//
// An **administrator** — principal-store's is_administrator on a human — is
// unrestricted, like the internal service: every board, every card, every list,
// whether or not anything was granted. It is read from principal-store on each
// request, so a demotion bites at once.
//
// Access is per board. A card is visible when it sits on at least one board the
// principal can view, and changeable only when the principal can edit every
// board it sits on — a card's content is one noteboard item shared by all its
// boards, so an editor on one board must not rewrite a card on a board they
// cannot see. can_administer includes can_edit, which includes can_view; that
// ordering is kanban-store's rule, and grant-store stores the three as
// independent tuples.
//
// Every route names its rule where it is registered, in routes.go, so a route
// cannot be added without deciding who may use it.

// Caller is who a request comes from, as the mounting server verified it.
type Caller struct {
	// InternalService is the server itself, or a caller holding its service
	// token: past every board check, as kanban-store's own service token was.
	InternalService bool
	// PrincipalID is the principal a request acts as; empty for the internal
	// service.
	PrincipalID string
	// SessionAgentOfSessionID is set when the credential was a session agent
	// token: the request acts as PrincipalID, but an agent in that session
	// sent it, not the person. A decision only a person may make is refused.
	SessionAgentOfSessionID string
}

type callerContextKey struct{}

// ContextWithCaller returns ctx carrying caller, for the gate to read.
func ContextWithCaller(ctx context.Context, caller Caller) context.Context {
	return context.WithValue(ctx, callerContextKey{}, caller)
}

// CallerFrom is the caller ctx carries; false when the mounting server named
// none.
func CallerFrom(ctx context.Context) (Caller, bool) {
	caller, named := ctx.Value(callerContextKey{}).(Caller)
	return caller, named
}

// callerOf is the request's caller; false when the mounting server named none.
func callerOf(r *http.Request) (Caller, bool) {
	return CallerFrom(r.Context())
}

// callerPrincipalID is the principal the request acts as: the gate's principal
// or an administrator. Empty for the internal service.
func callerPrincipalID(r *http.Request) string {
	caller, _ := callerOf(r)
	if caller.InternalService {
		return ""
	}
	return caller.PrincipalID
}

// BoardAccessLevel orders what a principal may do on one board.
type BoardAccessLevel int

const (
	BoardAccessNone BoardAccessLevel = iota
	BoardAccessView
	BoardAccessEdit
	BoardAccessAdminister
)

var boardAccessLevelOfRelation = map[string]BoardAccessLevel{
	grantstore.RelationCanView:       BoardAccessView,
	grantstore.RelationCanEdit:       BoardAccessEdit,
	grantstore.RelationCanAdminister: BoardAccessAdminister,
}

// PrincipalEnforcement is what every API needs to answer a request at all.
type PrincipalEnforcement struct {
	Grants grantstore.BoardGrants
}

// SetPrincipalEnforcement gives the API its grant-store. It panics on a nil
// one, at boot, because that would leave the store open while its log says it
// is checking callers.
func (a *API) SetPrincipalEnforcement(enforcement PrincipalEnforcement) {
	if enforcement.Grants == nil {
		panic("kanban-store: grant-store is required; board access is read from it on every request")
	}
	a.principalEnforcement = &enforcement
}

// PrincipalBoardAccess is one request's principal and what it may do on each
// board. A nil *PrincipalBoardAccess in a request context means unrestricted:
// an internal service sent the service token, or the principal is an
// administrator.
type PrincipalBoardAccess struct {
	PrincipalID string
	levels      map[string]BoardAccessLevel
}

// LevelOn is the principal's access to one board.
func (access *PrincipalBoardAccess) LevelOn(boardID string) BoardAccessLevel {
	return access.levels[boardID]
}

// ViewableBoardIDs is every board the principal can at least view.
func (access *PrincipalBoardAccess) ViewableBoardIDs() map[string]bool {
	viewable := map[string]bool{}
	for boardID, level := range access.levels {
		if level >= BoardAccessView {
			viewable[boardID] = true
		}
	}
	return viewable
}

// relationsHeldAt is every board relation that holds at a level, weakest first:
// the inclusion rule, applied once here so that no client re-implements it.
func relationsHeldAt(level BoardAccessLevel) []string {
	relations := []string{}
	for relation, levelOfRelation := range boardAccessLevelOfRelation {
		if levelOfRelation <= level {
			relations = append(relations, relation)
		}
	}
	sort.Slice(relations, func(i, j int) bool {
		return boardAccessLevelOfRelation[relations[i]] < boardAccessLevelOfRelation[relations[j]]
	})
	return relations
}

// callerAccessAt is the wire answer for a request whose caller holds level.
// A nil access is the service token or an administrator, for whom level is
// not consulted.
func callerAccessAt(r *http.Request, access *PrincipalBoardAccess, level BoardAccessLevel) model.CallerAccess {
	if access == nil {
		return model.CallerAccess{
			PrincipalID:  callerPrincipalID(r),
			Unrestricted: true,
			Relations:    relationsHeldAt(BoardAccessAdminister),
		}
	}
	return model.CallerAccess{PrincipalID: access.PrincipalID, Relations: relationsHeldAt(level)}
}

// levelOnCard is what a principal may do to a card, by the same rule
// requireOnCard refuses with: viewing needs view on any board the card sits
// on, and anything more needs it on every one of them.
func levelOnCard(access *PrincipalBoardAccess, boardIDsOfCard []string) BoardAccessLevel {
	seen := false
	lowest := BoardAccessAdminister
	for _, boardID := range boardIDsOfCard {
		level := access.LevelOn(boardID)
		if level >= BoardAccessView {
			seen = true
		}
		if level < lowest {
			lowest = level
		}
	}
	if !seen {
		return BoardAccessNone
	}
	if lowest < BoardAccessView {
		return BoardAccessView
	}
	return lowest
}

type principalBoardAccessContextKey struct{}

type serviceCallerContextKey struct{}

// calledWithServiceToken reports whether the request is the internal
// service's. An administrator is unrestricted too, but is a person: a route
// only an internal service may use asks this, not whether access is nil.
func calledWithServiceToken(r *http.Request) bool {
	service, _ := r.Context().Value(serviceCallerContextKey{}).(bool)
	return service
}

// principalBoardAccessFrom returns the request's access, nil when unrestricted.
func principalBoardAccessFrom(r *http.Request) *PrincipalBoardAccess {
	access, _ := r.Context().Value(principalBoardAccessContextKey{}).(*PrincipalBoardAccess)
	return access
}

// principalGate names the caller of every request: the internal service, an
// administrator, or a principal held to its board grants, whose access it puts
// in the context for each route's rule and each list handler to read.
func (a *API) principalGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		enforcement := a.principalEnforcement
		if enforcement == nil {
			// Nothing may answer without grant-store: a nil enforcement
			// here means the binary was wired wrong, and serving would serve
			// every board to anyone.
			writeError(w, http.StatusInternalServerError, "kanban-store has no grant-store configured, so no request can be authorized")
			return
		}
		if r.Method == http.MethodOptions || r.URL.Path == "/health" {
			next.ServeHTTP(w, r)
			return
		}
		caller, named := callerOf(r)
		if named && caller.InternalService {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), serviceCallerContextKey{}, true)))
			return
		}
		principalID := caller.PrincipalID
		if principalID == "" {
			writeError(w, http.StatusUnauthorized, "no caller: this store answers a principal or the internal service, as the server it is mounted in verified them")
			return
		}
		access, administrator, refusal := a.boardAccessOfPrincipal(principalID)
		if refusal != nil {
			writeError(w, refusal.Status, refusal.Message)
			return
		}
		if administrator {
			next.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalBoardAccessContextKey{}, access)))
	})
}

// boardAccessOfPrincipal reads what a principal may do on every board: from
// principal-store whether it exists, is enabled and is an administrator, and
// from grant-store its board grants. The gate asks it for the caller; a route
// that acts for someone other than its caller asks it for them. An unknown or
// disabled principal is refused 401, and an owner that cannot answer 502: a
// guess in either direction would be wrong.
func (a *API) boardAccessOfPrincipal(principalID string) (access *PrincipalBoardAccess, administrator bool, refusal *Refusal) {
	if !principalIDShape.MatchString(principalID) {
		return nil, false, &Refusal{Status: http.StatusUnauthorized, Message: fmt.Sprintf("the caller %q is not a principal-store id (principal_000001)", boundedtext.Value(principalID))}
	}
	// An administrator is past every rule; principal-store owns that fact.
	principal, err := a.principals.Get(principalID)
	if errors.Is(err, principalstore.ErrNotFound) {
		return nil, false, &Refusal{Status: http.StatusUnauthorized, Message: fmt.Sprintf("the caller %s does not exist in principal-store", boundedtext.Value(principalID))}
	}
	if err != nil {
		return nil, false, &Refusal{Status: http.StatusBadGateway, Message: "could not read the principal, so access is unknown and nothing is served: " + err.Error()}
	}
	if principal.Disabled() {
		return nil, false, &Refusal{Status: http.StatusUnauthorized, Message: fmt.Sprintf("the caller %s is disabled in principal-store", boundedtext.Value(principalID))}
	}
	if principal.IsAdministrator {
		return nil, true, nil
	}
	grants, err := a.principalEnforcement.Grants.EffectiveBoardGrants(principalID)
	if errors.Is(err, grantstore.ErrPrincipalNotFound) {
		return nil, false, &Refusal{Status: http.StatusUnauthorized, Message: err.Error()}
	}
	if err != nil {
		return nil, false, &Refusal{Status: http.StatusBadGateway, Message: "could not read board grants, so access is unknown and nothing is served: " + err.Error()}
	}
	access = &PrincipalBoardAccess{PrincipalID: principalID, levels: map[string]BoardAccessLevel{}}
	for _, grant := range grants {
		level, known := boardAccessLevelOfRelation[grant.Relation]
		if !known {
			// grant-store only returns relations it serves for boards; one this
			// store does not know grants nothing here rather than guessing.
			log.Printf("principal access: %s holds %q on board %s, which kanban-store does not enforce; ignored", principalID, grant.Relation, grant.BoardID)
			continue
		}
		if level > access.levels[grant.BoardID] {
			access.levels[grant.BoardID] = level
		}
	}
	return access, false, nil
}

// refuseUnseen is the answer for a board or card the principal cannot view: the
// same 404 as one that does not exist, so ids cannot be probed.
var refuseUnseen = &Refusal{Status: http.StatusNotFound, Message: "not found"}

func refuseBelow(needed BoardAccessLevel, what string) *Refusal {
	names := map[BoardAccessLevel]string{
		BoardAccessView: grantstore.RelationCanView, BoardAccessEdit: grantstore.RelationCanEdit, BoardAccessAdminister: grantstore.RelationCanAdminister,
	}
	return &Refusal{Status: http.StatusForbidden, Message: fmt.Sprintf("%s needs %s", what, names[needed])}
}

// requireOnBoard checks one board: unseen is 404, seen but short is 403, both
// as a *Refusal.
func requireOnBoard(access *PrincipalBoardAccess, boardID string, needed BoardAccessLevel, what string) error {
	level := access.LevelOn(boardID)
	if level < BoardAccessView {
		return refuseUnseen
	}
	if level < needed {
		return refuseBelow(needed, what)
	}
	return nil
}

// requireOnCard checks a card by the boards it sits on: viewing needs view on
// any of them, anything more needs that level on all of them. A card on no board
// is not visible to a principal at all.
func (a *API) requireOnCard(access *PrincipalBoardAccess, cardID string, needed BoardAccessLevel, what string) error {
	boardIDs, err := a.boardIDsOfCard(cardID)
	if err != nil {
		return err
	}
	level := levelOnCard(access, boardIDs)
	if level < BoardAccessView {
		return refuseUnseen
	}
	if level < needed {
		return refuseBelow(needed, what+" (on every board the card sits on)")
	}
	return nil
}

// cardVisibleTo reports whether an unrestricted request, or a principal that can
// view at least one of the card's boards, may see the card. List handlers use it.
func (a *API) cardVisibleTo(access *PrincipalBoardAccess, cardID string) (bool, error) {
	if access == nil {
		return true, nil
	}
	boardIDs, err := a.boardIDsOfCard(cardID)
	if err != nil {
		return false, err
	}
	for _, boardID := range boardIDs {
		if access.LevelOn(boardID) >= BoardAccessView {
			return true, nil
		}
	}
	return false, nil
}
