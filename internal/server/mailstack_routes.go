package server

// mailstack, run in this process (internal/mail). Its routes stay
// where the identity-carrying proxy put them: /mail/<rest> answers
// mailstack's /<rest>.
//
// The standalone service took one bearer token from every caller and
// trusted X-Principal-Id beside it. In this process mailstack reads its
// caller from the request context, set here from the credential request
// authorization verified, so no header a client sends can name the caller,
// and the bearer retires. The internal service — this server's own service
// token, naming nobody — is unrestricted, as the bearer's holder was; a
// principal is narrowed to its mail grants and the messages its tickets
// link, read from principal-store, grant-store and kanban-store in this
// process. Pushed delivery is the one route that takes neither: a sender
// presents an ingress credential, which mailstack checks itself.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/server/routeaccess"

	"github.com/kayushkin/llm-bridge-server/internal/access/login"

	"github.com/kayushkin/llm-bridge-server/internal/httproutes"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"

	"github.com/kayushkin/llm-bridge-server/internal/httpjson"

	"github.com/kayushkin/llm-bridge-server/internal/access"
	"github.com/kayushkin/llm-bridge-server/internal/access/grants"
	"github.com/kayushkin/llm-bridge-server/internal/access/principals"
	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/mail"
	mailfilestore "github.com/kayushkin/llm-bridge-server/internal/mail/filestore"
	issuesapi "github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/api"
)

// errMailstackOff is a use of mailstack on a server that never enabled it.
var errMailstackOff = errors.New("mailstack is off: EnableMail was never called on this server")

// EnableMail serves mailstack from mail. main calls it once, after
// EnableAccess and EnableIssues and before the server listens; until
// then, and in a test that never calls it, /mail/ answers 503 and
// triage's sender lookup is off.
func (s *Server) EnableMail(mail *mail.Server) {
	s.mailstack.Store(mail)
	s.mailMessages = mail
}

// MailstackPeopleDirectory is what mailstack reads a person's access from:
// principal-store and grant-store in this process, and kanban-store once
// EnableIssues has run.
func (s *Server) MailstackPeopleDirectory(stores *access.Stores) mail.PeopleDirectory {
	return mailstackPeopleDirectory{server: s, principals: stores.Principals, grants: stores.Grants,
		directory: access.GrantsPrincipalDirectory(stores.Principals)}
}

// MailstackFileStore is file-store as mailstack keeps attachment bytes: the
// module in this process, called in Go. Until EnableFiles each call fails,
// and mailstack refuses attachments.
func (s *Server) MailstackFileStore() mailfilestore.Files {
	return mailstackFileStore{server: s}
}

// serveMailstack answers /mail/<rest> with mailstack's /<rest>, as
// caller.
func (s *Server) serveMailstack(w http.ResponseWriter, r *http.Request, caller *mail.Caller) {
	mailServer := s.mailstack.Load()
	if mailServer == nil {
		httpjson.WriteJSONError(w, http.StatusServiceUnavailable, "mailstack_off", errMailstackOff.Error())
		return
	}
	storePath, err := url.Parse(httproutes.EscapedPathAfterPrefix(r.URL, routeaccess.MailMountPrefix))
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_path", fmt.Sprintf("the path after %s/ is not one mailstack can read: %v", routeaccess.MailMountPrefix, err))
		return
	}
	ctx := r.Context()
	if caller != nil {
		ctx = mail.ContextWithCaller(ctx, *caller)
	}
	served := r.Clone(ctx)
	served.URL.Path = storePath.Path
	served.URL.RawPath = storePath.RawPath
	served.RequestURI = served.URL.RequestURI()
	// mailstack reads none of these, and none is its business: the caller is
	// in the context.
	for key := range served.Header {
		for _, removed := range requestHeadersNeverForwardedToStores {
			if strings.EqualFold(key, removed) {
				delete(served.Header, key)
			}
		}
	}
	login.RemoveCookieFromRequestHeader(served.Header, login.LoginSessionCookieName)
	mailServer.Handler().ServeHTTP(w, served)
}

// handleMailstackAsCaller answers /mail/<rest> as the verified caller.
func (s *Server) handleMailstackAsCaller(w http.ResponseWriter, r *http.Request) {
	var caller mail.Caller
	if principalID, identified := requestcaller.PrincipalIdentityOfRequest(r); identified {
		// An agent with its session's token acts as the session's
		// principal and is not that person: mailstack refuses it wherever
		// only a person may decide.
		verified, _ := requestcaller.FromRequest(r)
		caller = mail.Caller{PrincipalID: principalID, SessionAgentOfSessionID: verified.SessionAgentTokenOfSessionID}
	} else if s.requestIsTheInternalServiceActingAsItself(r) {
		caller = mail.Caller{InternalService: true}
	} else {
		// Request authorization lets nothing else through to a store route.
		httpjson.WriteJSONError(w, http.StatusUnauthorized, "mailstack_requires_a_caller",
			routeaccess.MailMountPrefix+"/ answers a principal or this server's service token")
		return
	}
	s.serveMailstack(w, r, &caller)
}

// handleMailstackIngressDelivery answers pushed delivery, and a source's
// check of what was stored, with no caller: mailstack checks the
// X-Mailstack-Ingress-Token the sender presents against its ingress
// credentials, and that credential delivers into its accounts, asks what
// they hold of the messages it names, and does nothing else.
func (s *Server) handleMailstackIngressDelivery(w http.ResponseWriter, r *http.Request) {
	s.serveMailstack(w, r, nil)
}

// checkMailAccountExists is grant-store's check that a mail_account grant
// names an account mailstack has.
func (s *Server) checkMailAccountExists(accountID string) error {
	mail := s.mailstack.Load()
	if mail == nil {
		return fmt.Errorf("%w, so mail account %q cannot be checked", errMailstackOff, accountID)
	}
	exists, err := mail.AccountExists(accountID)
	if err != nil {
		return fmt.Errorf("mailstack: reading account %s: %w", accountID, err)
	}
	if !exists {
		return fmt.Errorf("%w: mailstack has no account %q", grants.ErrResourceNotFound, accountID)
	}
	return nil
}

// mailstackPeopleDirectory answers mailstack's questions about a person from
// the stores in this process, as mailstack asked the standalone stores over
// HTTP with their service tokens.
type mailstackPeopleDirectory struct {
	server     *Server
	principals *principals.Store
	grants     *grants.Store
	directory  grants.PrincipalDirectory
}

func (d mailstackPeopleDirectory) Principal(ctx context.Context, principalID string) (mail.PrincipalFacts, error) {
	principal, err := d.principals.Get(ctx, principalID, false)
	if errors.Is(err, principals.ErrNotFound) {
		return mail.PrincipalFacts{}, mail.ErrPrincipalUnknown
	}
	if err != nil {
		return mail.PrincipalFacts{}, fmt.Errorf("reading %s: %w", principalID, err)
	}
	return mail.PrincipalFacts{Kind: principal.Kind, Disabled: principal.DisabledAt != 0, IsAdministrator: principal.IsAdministrator}, nil
}

func (d mailstackPeopleDirectory) MailGrants(ctx context.Context, principalID string) ([]mail.MailGrant, error) {
	effective, err := d.grants.Effective(ctx, d.directory, principalID, "", grants.ResourceTypeMailAccount)
	if errors.Is(err, grants.ErrNotFound) {
		return nil, mail.ErrPrincipalUnknown
	}
	if err != nil {
		return nil, fmt.Errorf("the mail grants of %s: %w", principalID, err)
	}
	held := make([]mail.MailGrant, 0, len(effective))
	for _, grant := range effective {
		held = append(held, mail.MailGrant{Relation: grant.Relation, AccountID: grant.ResourceID})
	}
	return held, nil
}

func (d mailstackPeopleDirectory) MessagesVisibleThroughTickets(ctx context.Context, principalID string, locators []string) ([]bool, error) {
	handlers := d.server.kanbanStore.Load()
	if handlers == nil || handlers.api == nil {
		return nil, fmt.Errorf("%w, so no ticket can show a message", errKanbanStoreOff)
	}
	return handlers.api.EntitiesVisibleToPrincipal(principalID, mailstackEmailEntityType, locators)
}

// mailstackEmailEntityType is the kanban entity type a card links a message
// by, its ref the message's locator "<account_id>:<id>": reference-store's
// email type.
const mailstackEmailEntityType = "email"

// MailstackTicketMailSwitches are the three stored settings that turn on
// mail that belongs to tickets, each read at the time of use.
func (s *Server) MailstackTicketMailSwitches() (ticketIntake, replyDrafts, outbound func() bool) {
	return func() bool { return s.settings.Boolean(config.SettingMailTicketIntakeEnabled) },
		func() bool { return s.settings.Boolean(config.SettingMailReplyDraftsEnabled) },
		func() bool { return s.settings.Boolean(config.SettingMailOutboundEnabled) }
}

// MailstackTickets is issues as mailstack asks it about cards: kanban-store
// in this process, called in Go once EnableIssues has run. Until then every
// call fails, and mailstack links nothing.
func (s *Server) MailstackTickets() mail.Tickets { return mailstackTickets{server: s} }

type mailstackTickets struct{ server *Server }

func (t mailstackTickets) issues() (*issuesapi.API, error) {
	handlers := t.server.kanbanStore.Load()
	if handlers == nil || handlers.api == nil {
		return nil, fmt.Errorf("%w, so no card can be read or linked", errKanbanStoreOff)
	}
	return handlers.api, nil
}

func (t mailstackTickets) CardAccess(ctx context.Context, principalID, cardID string) (mail.TicketCardAccess, error) {
	issues, err := t.issues()
	if err != nil {
		return mail.TicketCardAccess{}, err
	}
	mayView, mayEdit, err := issues.CardAccessOfPrincipal(principalID, cardID)
	if errors.Is(err, issuesapi.ErrPrincipalRefused) {
		return mail.TicketCardAccess{}, fmt.Errorf("%w: %v", mail.ErrPrincipalUnknown, err)
	}
	if err != nil {
		return mail.TicketCardAccess{}, err
	}
	return mail.TicketCardAccess{MayView: mayView, MayEdit: mayEdit}, nil
}

func (t mailstackTickets) CardExists(ctx context.Context, cardID string) (bool, error) {
	issues, err := t.issues()
	if err != nil {
		return false, err
	}
	return issues.CardIsOnABoard(cardID)
}

func (t mailstackTickets) CardsLinkingMessage(ctx context.Context, locator string) ([]string, error) {
	issues, err := t.issues()
	if err != nil {
		return nil, err
	}
	return issues.CardsLinkingEntity(mailstackEmailEntityType, locator)
}

func (t mailstackTickets) LinkMessageToCard(ctx context.Context, link mail.TicketMessageLink) (mail.TicketLinkReceipt, error) {
	issues, err := t.issues()
	if err != nil {
		return mail.TicketLinkReceipt{}, err
	}
	caller := issuesapi.Caller{InternalService: true}
	if link.ByPrincipalID != "" {
		caller = issuesapi.Caller{PrincipalID: link.ByPrincipalID}
	}
	created, wasCreated, err := issues.LinkMailMessageToCard(caller, link.CardID, issuesapi.MailMessageLink{
		Locator: link.Locator, Sent: link.Sent, OccurredAt: link.OccurredAt, Actor: link.Actor})
	var refused *issuesapi.Refusal
	if errors.As(err, &refused) && refused.Status < http.StatusInternalServerError {
		// The owner's own answer, passed on with its status and words.
		return mail.TicketLinkReceipt{}, &mail.TicketRefusal{Status: refused.Status, Message: refused.Message}
	}
	if err != nil {
		return mail.TicketLinkReceipt{}, err
	}
	return mail.TicketLinkReceipt{LinkID: created.ID, Created: wasCreated}, nil
}
