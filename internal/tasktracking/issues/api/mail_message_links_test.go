package api_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/api"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
)

// The mail module asks these in Go: what a person may do with a card, which
// cards link a message, and for a message to be linked once.

func TestCardAccessOfPrincipalFollowsTheBoardRules(t *testing.T) {
	issues, grants, _ := setupAPIWithPrincipalEnforcement(t)
	f := buildTwoBoards(t, callerFromTestHeaders(issues.Handler()), grants)

	for name, attempt := range map[string]struct {
		principalID, cardID string
		mayView, mayEdit    bool
	}{
		"an editor of the card's board":                   {alice, f.supportCardID, true, true},
		"a viewer of the card's board":                    {bob, f.financeCardID, true, false},
		"nobody on the card's board":                      {bob, f.supportCardID, false, false},
		"an editor of one of a shared card's two boards":  {alice, f.sharedCardID, true, false},
		"an administrator of the deployment":              {deploymentAdministrator, f.financeCardID, true, true},
		"a card that does not exist":                      {alice, "00000000-0000-4000-8000-000000000000", false, false},
		"an administrator, of a card that does not exist": {deploymentAdministrator, "00000000-0000-4000-8000-000000000000", false, false},
	} {
		mayView, mayEdit, err := issues.CardAccessOfPrincipal(attempt.principalID, attempt.cardID)
		if err != nil || mayView != attempt.mayView || mayEdit != attempt.mayEdit {
			t.Errorf("%s: view %v, edit %v, %v; want view %v, edit %v", name, mayView, mayEdit, err, attempt.mayView, attempt.mayEdit)
		}
	}
	if _, _, err := issues.CardAccessOfPrincipal("principal_999999", f.supportCardID); !errors.Is(err, api.ErrPrincipalRefused) {
		t.Fatalf("a principal principal-store does not know: %v, want ErrPrincipalRefused", err)
	}
	if _, _, err := issues.CardAccessOfPrincipal(disabledPrincipal, f.supportCardID); !errors.Is(err, api.ErrPrincipalRefused) {
		t.Fatalf("a disabled principal: %v, want ErrPrincipalRefused", err)
	}
	for cardID, want := range map[string]bool{f.supportCardID: true, "00000000-0000-4000-8000-000000000000": false} {
		if onBoard, err := issues.CardIsOnABoard(cardID); err != nil || onBoard != want {
			t.Errorf("CardIsOnABoard(%s) = %v, %v; want %v", cardID, onBoard, err, want)
		}
	}
}

func TestAMailMessageIsLinkedToACardOnce(t *testing.T) {
	issues, grants, _ := setupAPIWithPrincipalEnforcement(t)
	h := callerFromTestHeaders(issues.Handler())
	f := buildTwoBoards(t, h, grants)
	received := time.Date(2026, 10, 19, 8, 0, 0, 0, time.UTC)
	eventsOf := func(cardID string, kind model.EventKind) []model.CardEvent {
		t.Helper()
		var events, found []model.CardEvent
		decodeSuccessfulResponse(t, requestAs(t, h, asService, "GET", "/cards/"+cardID+"/events", nil), &events)
		for _, event := range events {
			if event.Kind == kind {
				found = append(found, event)
			}
		}
		return found
	}

	link, created, err := issues.LinkMailMessageToCard(api.Caller{PrincipalID: alice}, f.supportCardID,
		api.MailMessageLink{Locator: "desk:message-1", OccurredAt: received, Actor: "ignored for a person"})
	if err != nil || !created || link.EntityType != "email" || link.EntityRef != "desk:message-1" {
		t.Fatalf("the first link: %+v, created %v, %v", link, created, err)
	}
	// Asked again, by anyone who may, it answers the same link and the
	// timeline does not grow.
	for _, caller := range []api.Caller{{PrincipalID: alice}, {InternalService: true}, {PrincipalID: deploymentAdministrator}} {
		again, created, err := issues.LinkMailMessageToCard(caller, f.supportCardID, api.MailMessageLink{Locator: "desk:message-1", OccurredAt: received})
		if err != nil || created || again.ID != link.ID {
			t.Fatalf("the link asked again by %+v: %+v, created %v, %v", caller, again, created, err)
		}
	}
	arrivals := eventsOf(f.supportCardID, model.EventEmailReceived)
	if len(arrivals) != 1 || arrivals[0].Actor != alice || !arrivals[0].OccurredAt.Equal(received) || arrivals[0].ClockState != model.ClockRunning {
		t.Fatalf("the arrivals on the timeline: %+v, want one, by the person, at the time the message arrived", arrivals)
	}
	var detail struct {
		EntityType string `json:"entity_type"`
		EntityRef  string `json:"entity_ref"`
	}
	if err := json.Unmarshal(arrivals[0].Detail, &detail); err != nil || detail.EntityType != "email" || detail.EntityRef != "desk:message-1" {
		t.Fatalf("the arrival's detail: %s, %v", arrivals[0].Detail, err)
	}

	// A reply of ours going out is its own kind of event, which pauses the
	// clock, and the module that links it names who authorized it.
	sent, created, err := issues.LinkMailMessageToCard(api.Caller{InternalService: true}, f.supportCardID,
		api.MailMessageLink{Locator: "desk:message-2", Sent: true, OccurredAt: received.Add(time.Hour), Actor: alice})
	if err != nil || !created || sent.ID == link.ID {
		t.Fatalf("the link of a sent message: %+v, created %v, %v", sent, created, err)
	}
	replies := eventsOf(f.supportCardID, model.EventEmailSent)
	if len(replies) != 1 || replies[0].Actor != alice || replies[0].ClockState != model.ClockPaused || len(eventsOf(f.supportCardID, model.EventEmailReceived)) != 1 {
		t.Fatalf("the replies on the timeline: %+v", replies)
	}

	cards, err := issues.CardsLinkingEntity("email", "desk:message-1")
	if err != nil || len(cards) != 1 || cards[0] != f.supportCardID {
		t.Fatalf("the cards linking the message: %v, %v", cards, err)
	}
	if cards, err := issues.CardsLinkingEntity("email", "desk:nobody-linked-this"); err != nil || len(cards) != 0 {
		t.Fatalf("the cards linking an unlinked message: %v, %v", cards, err)
	}

	// Whoever may not edit the card links nothing, and is answered as the
	// route would answer them.
	for name, attempt := range map[string]struct {
		caller api.Caller
		cardID string
		link   api.MailMessageLink
		status int
	}{
		"a viewer of another board":     {api.Caller{PrincipalID: bob}, f.supportCardID, api.MailMessageLink{Locator: "desk:message-3"}, http.StatusNotFound},
		"a viewer of the card's board":  {api.Caller{PrincipalID: bob}, f.financeCardID, api.MailMessageLink{Locator: "desk:message-3"}, http.StatusForbidden},
		"a link with no locator":        {api.Caller{InternalService: true}, f.supportCardID, api.MailMessageLink{}, http.StatusBadRequest},
		"a card that does not exist":    {api.Caller{InternalService: true}, "00000000-0000-4000-8000-000000000000", api.MailMessageLink{Locator: "desk:message-3"}, http.StatusNotFound},
		"a caller that names no caller": {api.Caller{}, f.supportCardID, api.MailMessageLink{Locator: "desk:message-3"}, http.StatusUnauthorized},
	} {
		_, created, err := issues.LinkMailMessageToCard(attempt.caller, attempt.cardID, attempt.link)
		var refused *api.Refusal
		if !errors.As(err, &refused) || refused.Status != attempt.status || created {
			t.Errorf("%s: created %v, %v; want a refusal with status %d", name, created, err, attempt.status)
		}
	}
	if cards, _ := issues.CardsLinkingEntity("email", "desk:message-3"); len(cards) != 0 {
		t.Fatalf("a refused link was made: %v", cards)
	}
}
