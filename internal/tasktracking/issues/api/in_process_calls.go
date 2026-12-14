package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/db"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/issuecontent"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
	"github.com/kayushkin/llm-bridge/msg"
)

// The reads and writes the server this store is mounted in makes of it, as
// Go calls. Each one is the code its route runs, and each holds the caller to
// the rule its route holds a request to (routes.go), so a call
// is refused exactly as the route would refuse it: a board or card the caller
// may not view is a 404 Refusal, one it may view but not change a 403.

// Refusal is kanban-store saying no to a Go call: the status its route
// answers and the message it writes.
type Refusal struct {
	Status  int
	Message string
	// body is what the route writes when it is not {"error": Message}: a
	// classification refusal's code, or noteboard's own answer as it came.
	body any
	raw  []byte
}

func (refusal *Refusal) Error() string {
	return fmt.Sprintf("status %d: %s", refusal.Status, refusal.Message)
}

// writeRefusal answers err as its route does: a Refusal with its status and
// body, anything else 500.
func writeRefusal(w http.ResponseWriter, err error) {
	var refusal *Refusal
	if !errors.As(err, &refusal) {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	switch {
	case refusal.raw != nil:
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(refusal.Status)
		_, _ = w.Write(refusal.raw)
	case refusal.body != nil:
		writeJSON(w, refusal.Status, refusal.body)
	default:
		writeError(w, refusal.Status, refusal.Message)
	}
}

// dbRefusal is a database error as the routes answer it (mapDBErr).
func dbRefusal(err error) *Refusal {
	if errors.Is(err, db.ErrBoardChanged) {
		return &Refusal{Status: http.StatusConflict, Message: err.Error()}
	}
	if errors.Is(err, db.ErrNotFound) {
		return &Refusal{Status: http.StatusNotFound, Message: "not found"}
	}
	return &Refusal{Status: http.StatusInternalServerError, Message: err.Error()}
}

// authorizeCall is the gate for a Go call, as principalGate is for a
// request: the internal service and an administrator pass unrestricted (nil
// access), and any other principal is read from principal-store and
// grant-store and held to rule, the route table's rule for what it asks. A
// nil rule is a route the handler filters itself.
func (a *API) authorizeCall(caller Caller, rule func(*PrincipalBoardAccess) error) (*PrincipalBoardAccess, error) {
	if a.principalEnforcement == nil {
		return nil, &Refusal{Status: http.StatusInternalServerError, Message: "kanban-store has no grant-store configured, so no request can be authorized"}
	}
	if caller.InternalService {
		return nil, nil
	}
	if caller.PrincipalID == "" {
		return nil, &Refusal{Status: http.StatusUnauthorized, Message: "no caller: this store answers a principal or the internal service, as the server it is mounted in verified them"}
	}
	access, administrator, refusal := a.boardAccessOfPrincipal(caller.PrincipalID)
	if refusal != nil {
		return nil, refusal
	}
	if administrator {
		return nil, nil
	}
	if rule != nil {
		if err := rule(access); err != nil {
			return nil, err
		}
	}
	return access, nil
}

func (a *API) viewOnBoard(boardID, what string) func(*PrincipalBoardAccess) error {
	return func(access *PrincipalBoardAccess) error {
		return requireOnBoard(access, boardID, BoardAccessView, what)
	}
}

func (a *API) calledOnCard(cardID string, needed BoardAccessLevel, what string) func(*PrincipalBoardAccess) error {
	return func(access *PrincipalBoardAccess) error {
		return a.requireOnCard(access, cardID, needed, what)
	}
}

// EntityCards is GET /entities/{type}/{ref}/cards: every card linked to
// the entity that the caller may see, oldest link first.
func (a *API) EntityCards(caller Caller, entityType, entityRef string) ([]model.EntityCardView, error) {
	access, err := a.authorizeCall(caller, nil)
	if err != nil {
		return nil, err
	}
	return a.entityCardsFor(access, entityType, entityRef)
}

// CardLinks is GET /cards/{id}/links.
func (a *API) CardLinks(caller Caller, cardID string) ([]model.CardLink, error) {
	if _, err := a.authorizeCall(caller, a.calledOnCard(cardID, BoardAccessView, "GET /cards/"+cardID+"/links")); err != nil {
		return nil, err
	}
	return a.cardLinksOf(cardID)
}

// RecordCardEvent is POST /cards/{id}/events.
func (a *API) RecordCardEvent(caller Caller, cardID string, request model.CreateCardEventRequest) (*model.CardEvent, error) {
	access, err := a.authorizeCall(caller, a.calledOnCard(cardID, BoardAccessEdit, "POST /cards/"+cardID+"/events"))
	if err != nil {
		return nil, err
	}
	actor := ""
	if access != nil {
		actor = access.PrincipalID
	}
	return a.recordCardEvent(cardID, request, actor)
}

// CardTags is the tags of a card, as GET /cards/{id} answers them on its
// noteboard item. A noteboard item on no board is not a card (404), and a
// card whose noteboard item is gone has no tags to read (404 too).
func (a *API) CardTags(caller Caller, cardID string) ([]string, error) {
	if _, err := a.authorizeCall(caller, a.calledOnCard(cardID, BoardAccessView, "GET /cards/"+cardID)); err != nil {
		return nil, err
	}
	placements, err := a.store.ListPlacementsByCard(cardID)
	if err != nil {
		return nil, &Refusal{Status: http.StatusInternalServerError, Message: err.Error()}
	}
	if len(placements) == 0 {
		return nil, &Refusal{Status: http.StatusNotFound, Message: "not found"}
	}
	item, err := a.issueContent.GetItem(cardID)
	if issuecontent.IsNotFound(err) {
		return nil, &Refusal{Status: http.StatusNotFound, Message: "card " + cardID + " has no noteboard item"}
	}
	if err != nil {
		return nil, &Refusal{Status: http.StatusBadGateway, Message: err.Error()}
	}
	tags, err := tagsOfNoteboardItem(item)
	if err != nil {
		return nil, &Refusal{Status: http.StatusBadGateway, Message: err.Error()}
	}
	return tags, nil
}

// BoardEffectiveDefaults is GET /boards/{id}/effective-defaults?tag=….
func (a *API) BoardEffectiveDefaults(caller Caller, boardID string, tags []string) (*model.EffectiveDefaults, error) {
	if _, err := a.authorizeCall(caller, a.viewOnBoard(boardID, "GET /boards/"+boardID+"/effective-defaults")); err != nil {
		return nil, err
	}
	resolved, err := a.effectiveDefaultsFor(boardID, tags)
	if err != nil {
		return nil, dbRefusal(err)
	}
	return resolved, nil
}

// CardEffectiveDefaults is GET /boards/{id}/cards/{card_id}/effective-defaults.
func (a *API) CardEffectiveDefaults(caller Caller, boardID, cardID string) (*model.EffectiveDefaults, error) {
	if _, err := a.authorizeCall(caller, a.viewOnBoard(boardID, "GET /boards/"+boardID+"/cards/"+cardID+"/effective-defaults")); err != nil {
		return nil, err
	}
	return a.cardEffectiveDefaultsFor(boardID, cardID)
}

// BoardClassification is GET /boards/{id}/classification.
func (a *API) BoardClassification(caller Caller, boardID string) (*msg.BoardClassification, error) {
	access, err := a.authorizeCall(caller, a.viewOnBoard(boardID, "GET /boards/"+boardID+"/classification"))
	if err != nil {
		return nil, err
	}
	return a.boardClassificationFor(access, boardID)
}

// BoardCardPage is GET /boards/{id}/card-page, with query its query
// string's values.
func (a *API) BoardCardPage(caller Caller, boardID string, query url.Values) (*model.BoardCardPage, error) {
	access, err := a.authorizeCall(caller, a.viewOnBoard(boardID, "GET /boards/"+boardID+"/card-page"))
	if err != nil {
		return nil, err
	}
	return a.boardCardPageFor(access, boardID, query)
}

// PublishClassificationDecision is POST /boards/{id}/classification/decisions,
// the classifier's alone: only the internal service may publish. created is
// false when the same decision was published before.
func (a *API) PublishClassificationDecision(caller Caller, publication msg.BoardClassificationDecisionPublication) (*model.ClassificationDecision, bool, error) {
	if !caller.InternalService {
		// The route table's answer for a principal: unseen is 404, seen 403.
		// An administrator passes the gate and is refused by the handler.
		if _, err := a.authorizeCall(caller, func(access *PrincipalBoardAccess) error {
			if access.LevelOn(publication.BoardID) < BoardAccessView {
				return refuseUnseen
			}
			return nil
		}); err != nil {
			return nil, false, err
		}
		return nil, false, &Refusal{Status: http.StatusForbidden, Message: "decisions are published by the classifier, as the internal service",
			body: map[string]string{"code": "service_token_required", "error": "decisions are published by the classifier, as the internal service"}}
	}
	return a.publishClassificationDecisionFor(publication.BoardID, publication)
}

// Board is GET /boards/{id}: the board's own record.
func (a *API) Board(caller Caller, boardID string) (*model.Board, error) {
	if _, err := a.authorizeCall(caller, a.viewOnBoard(boardID, "GET /boards/"+boardID)); err != nil {
		return nil, err
	}
	board, err := a.store.GetBoard(boardID)
	if err != nil {
		return nil, dbRefusal(err)
	}
	return board, nil
}

// EntityTags is GET /entities/{type}/{ref}/tags. Entity tags are one tag
// space shared by every board and every kind of entity, so a principal is
// refused them, as the route refuses one.
func (a *API) EntityTags(caller Caller, entityType, entityRef string) ([]model.EntityTag, error) {
	if _, err := a.authorizeCall(caller, func(*PrincipalBoardAccess) error {
		return &Refusal{Status: http.StatusForbidden, Message: "entity tags are not available under principal enforcement"}
	}); err != nil {
		return nil, err
	}
	tags, err := a.store.ListEntityTags(entityType, entityRef)
	if err != nil {
		return nil, &Refusal{Status: http.StatusInternalServerError, Message: err.Error()}
	}
	return tags, nil
}

// CardPlacementsAndLinks is the part of GET /cards/{id} that says where a
// card sits and what it links: the placements the caller may see, and every
// link. A noteboard item on no board is not a card (404).
func (a *API) CardPlacementsAndLinks(caller Caller, cardID string) ([]*model.Placement, []model.CardLink, error) {
	access, err := a.authorizeCall(caller, a.calledOnCard(cardID, BoardAccessView, "GET /cards/"+cardID))
	if err != nil {
		return nil, nil, err
	}
	placements, err := a.store.ListPlacementsByCard(cardID)
	if err != nil {
		return nil, nil, &Refusal{Status: http.StatusInternalServerError, Message: err.Error()}
	}
	if len(placements) == 0 {
		return nil, nil, &Refusal{Status: http.StatusNotFound, Message: "not found"}
	}
	visible := []*model.Placement{}
	for _, placement := range placements {
		if access == nil || access.LevelOn(placement.BoardID) >= BoardAccessView {
			visible = append(visible, placement)
		}
	}
	links, err := a.store.ListCardLinks(cardID)
	if err != nil {
		return nil, nil, &Refusal{Status: http.StatusInternalServerError, Message: err.Error()}
	}
	return visible, links, nil
}

// ColumnCard is one card of a column page: where it sits and what it links.
type ColumnCard struct {
	Placement *model.Placement
	Links     []model.CardLink
}

// ColumnCardsAndLinks is one page of a column's cards in stored order, as GET
// /columns/{id}/cards?limit=&offset= pages them with no filter: each
// card's placement and links, the column's board and how many cards the
// column holds.
func (a *API) ColumnCardsAndLinks(caller Caller, columnID string, limit, offset int) (string, int, []ColumnCard, error) {
	column, err := a.store.GetColumn(columnID)
	if err != nil {
		return "", 0, nil, dbRefusal(err)
	}
	if _, err := a.authorizeCall(caller, a.viewOnBoard(column.BoardID, "GET /columns/"+columnID+"/cards")); err != nil {
		return "", 0, nil, err
	}
	if offset < 0 {
		offset = 0
	}
	placements, _, total, err := a.columnPage(columnID, db.CardFilter{}, cardContentQuery{}, limit, offset)
	if err != nil {
		return "", 0, nil, cardReadRefusal(err)
	}
	ids := make([]string, len(placements))
	for i, placement := range placements {
		ids[i] = placement.CardID
	}
	linksByCard, err := a.store.ListCardLinksForCards(ids)
	if err != nil {
		return "", 0, nil, &Refusal{Status: http.StatusInternalServerError, Message: err.Error()}
	}
	cards := make([]ColumnCard, len(placements))
	for i, placement := range placements {
		cards[i] = ColumnCard{Placement: placement, Links: linksByCard[placement.CardID]}
	}
	return column.BoardID, total, cards, nil
}

// MailMessageLink is one message of the mail module to link to a card as an
// email entity, whose ref is the message's locator "<account_id>:<id>".
type MailMessageLink struct {
	Locator string
	// Label is shown on the link; empty leaves it blank.
	Label string
	// Sent says the message is one of ours going out, which joins the
	// timeline as email_sent; otherwise it is email_received, as POST
	// /cards/{id}/links records an email link.
	Sent bool
	// OccurredAt is when the message was received or sent; zero is now.
	OccurredAt time.Time
	// Actor names who caused the link when the caller is the internal
	// service; a principal's own id is used otherwise.
	Actor string
}

// CardAccessOfPrincipal says whether principalID may view and may edit the
// card, as the route table would decide for a request of theirs: edit means
// edit on every board the card sits on. A card that is on no board, or on
// none the principal may view, is neither. A principal principal-store does
// not know or has disabled wraps ErrPrincipalRefused.
func (a *API) CardAccessOfPrincipal(principalID, cardID string) (mayView, mayEdit bool, err error) {
	return a.accessOfPrincipalThroughBoards(principalID, cardID, a.boardIDsOfCard)
}

// TicketAccessOfPrincipal is CardAccessOfPrincipal for the mail module, which
// a card opens only while it is a ticket: an ordinary card is neither, whatever
// its boards allow the principal.
func (a *API) TicketAccessOfPrincipal(principalID, cardID string) (mayView, mayEdit bool, err error) {
	return a.accessOfPrincipalThroughBoards(principalID, cardID, a.ticketBoardIDs)
}

// accessOfPrincipalThroughBoards decides view and edit from the boards
// boardIDsOf answers for the card. No board is neither, for an administrator
// too.
func (a *API) accessOfPrincipalThroughBoards(principalID, cardID string, boardIDsOf func(cardID string) ([]string, error)) (mayView, mayEdit bool, err error) {
	if a.principalEnforcement == nil {
		return false, false, errors.New("kanban-store has no grant-store configured, so no principal's access can be read")
	}
	access, administrator, refusal := a.boardAccessOfPrincipal(principalID)
	if refusal != nil {
		if refusal.Status == http.StatusUnauthorized {
			return false, false, fmt.Errorf("%w: %s", ErrPrincipalRefused, refusal.Message)
		}
		return false, false, errors.New(refusal.Message)
	}
	boardIDs, err := boardIDsOf(cardID)
	if err != nil {
		return false, false, fmt.Errorf("kanban-store: the boards of card %s: %w", cardID, err)
	}
	if len(boardIDs) == 0 {
		return false, false, nil
	}
	if administrator {
		return true, true, nil
	}
	level := levelOnCard(access, boardIDs)
	return level >= BoardAccessView, level >= BoardAccessEdit, nil
}

// ticketBoardIDs lists the boards a ticket is placed on. An ordinary card,
// and an id that names no card, has none.
func (a *API) ticketBoardIDs(cardID string) ([]string, error) {
	_, err := a.store.GetTicket(cardID)
	if errors.Is(err, db.ErrNotFound) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	return a.boardIDsOfCard(cardID)
}

// TicketIsOnABoard reports whether the id names a ticket placed on at least
// one board. An ordinary card on a board is not one.
func (a *API) TicketIsOnABoard(cardID string) (bool, error) {
	boardIDs, err := a.ticketBoardIDs(cardID)
	if err != nil {
		return false, fmt.Errorf("kanban-store: the boards of card %s: %w", cardID, err)
	}
	return len(boardIDs) > 0, nil
}

// TicketsLinkingMessage is the id of every ticket placed on a board that links
// the message, oldest link first, whoever may see them. It is for the mail
// module, which decides by ids and shows nobody the tickets.
func (a *API) TicketsLinkingMessage(locator string) ([]string, error) {
	return a.store.TicketsLinkingEntity(mailMessageEntityType, locator)
}

// LinkMailMessageToTicket links a message to a ticket as an email entity, once:
// a card that already links it is answered with that link and created false,
// and nothing joins the timeline a second time. The caller needs edit on the
// card, as POST /cards/{id}/links does.
func (a *API) LinkMailMessageToTicket(caller Caller, cardID string, link MailMessageLink) (*model.CardLink, bool, error) {
	access, err := a.authorizeCall(caller, a.calledOnCard(cardID, BoardAccessEdit, "POST /cards/"+cardID+"/links"))
	if err != nil {
		return nil, false, err
	}
	if link.Locator == "" {
		return nil, false, &Refusal{Status: http.StatusBadRequest, Message: "a mail link needs the message's locator"}
	}
	onBoard, err := a.TicketIsOnABoard(cardID)
	if err != nil {
		return nil, false, &Refusal{Status: http.StatusInternalServerError, Message: err.Error()}
	}
	if !onBoard {
		return nil, false, &Refusal{Status: http.StatusNotFound, Message: "not found"}
	}
	existing, err := a.store.ListCardLinks(cardID)
	if err != nil {
		return nil, false, &Refusal{Status: http.StatusInternalServerError, Message: err.Error()}
	}
	for index := range existing {
		if existing[index].EntityType == mailMessageEntityType && existing[index].EntityRef == link.Locator {
			return &existing[index], false, nil
		}
	}
	request := &model.CreateCardLinkRequest{EntityType: mailMessageEntityType, EntityRef: link.Locator}
	if link.Label != "" {
		request.Label = &link.Label
	}
	created, err := a.store.CreateCardLink(cardID, request)
	if err != nil {
		return nil, false, &Refusal{Status: http.StatusInternalServerError, Message: err.Error()}
	}
	kind, state := model.EventEmailReceived, model.ClockRunning
	if link.Sent {
		kind, state = model.EventEmailSent, model.ClockPaused
	}
	actor := link.Actor
	if access != nil {
		actor = access.PrincipalID
	} else if caller.PrincipalID != "" {
		actor = caller.PrincipalID
	}
	occurred := created.CreatedAt
	if !link.OccurredAt.IsZero() {
		occurred = link.OccurredAt
	}
	if err := a.recordEventAndFireMessageTriggers(&model.CardEvent{
		CardID: cardID, Kind: kind, ClockState: state, Actor: actor,
		Summary: created.Label, OccurredAt: occurred,
		Detail: json.RawMessage(fmt.Sprintf(`{"entity_type":%q,"entity_ref":%q}`, mailMessageEntityType, link.Locator)),
	}); err != nil {
		return nil, false, &Refusal{Status: http.StatusInternalServerError, Message: "the link was made, but its event was not recorded: " + err.Error()}
	}
	return created, true, nil
}

// mailMessageEntityType is the entity type a card links a mail message by.
const mailMessageEntityType = "email"
