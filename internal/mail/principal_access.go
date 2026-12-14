package mail

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
)

// ─── Per-person access ──────────────────────────────────────────────────
//
// mailstack runs inside llm-bridge-server, which verifies every request's
// credential and says who the request is from in its context
// (ContextWithCaller). Nothing a client sends — no header, no body field —
// names the caller. There are two kinds:
//
//   - The internal service: the server itself, or a caller that presented its
//     service token. It is unrestricted, as a holder of the standalone
//     service's bearer token was.
//   - A principal, checked on every call, live, against the stores that own
//     the answer, so a revoked grant stops the next read:
//   - principal-store says whether the principal is an active human or an
//     active service, and whether a human is an administrator, which passes
//     every check;
//   - grant-store holds can_read_mail, can_import_mail and can_send_mail on
//     mail_account resources, the account ids here; can_import_mail includes
//     can_read_mail, and can_send_mail includes neither: it lets a person
//     authorize a reply to leave from the account and opens no mailbox;
//   - kanban-store says which messages the person sees through a ticket: a
//     ticket on a board they may view that links the message as an email
//     entity whose ref is the message's locator, "<account_id>:<id>". An
//     ordinary card shows nobody a message.
//
// A request with neither is 401.
//
// A service principal — a worker program with its own token, such as the
// email classifier — reaches mail only through the grants it holds:
// can_read_mail opens an account's reads, can_import_mail its imports and
// mailbox changes as well. Its administrator flag counts for nothing here, a
// ticket shows it nothing, and every route that decides or answers for a
// person (ticket intake, reply drafts, outbound mail) or that is for the
// internal service refuses it. Nineteen of this host's service principals are
// administrators; none of them reaches mail without a grant naming the
// account.
//
// A person may read a message with can_read_mail on its account or through a
// ticket. Everything wider than one message — a folder, a thread, a search —
// needs the account grant, because a ticket grants its own messages and not
// their neighbors. A message the person may not read is 404, as if it did not
// exist; an account route they hold no grant for is 403.
//
// The rule is strict: a person with no mail grant reads only what tickets
// show them. That differs from grant-store's lenient default on purpose —
// mail is the one store here where "not restricted" would mean "reads
// everyone's mail".

// Caller is who a request comes from, as the mounting server verified it.
type Caller struct {
	// InternalService is the server itself, or a caller holding its service
	// token: past every check.
	InternalService bool
	// PrincipalID is the principal a request acts as; empty for the internal
	// service.
	PrincipalID string
	// SessionAgentOfSessionID is set when the request came from an agent
	// with its session's token: it acts as PrincipalID, and it is not that
	// person. Where only a person may decide, it is refused.
	SessionAgentOfSessionID string
}

type callerContextKey struct{}

// ContextWithCaller returns ctx carrying caller, for routeFor to read.
func ContextWithCaller(ctx context.Context, caller Caller) context.Context {
	return context.WithValue(ctx, callerContextKey{}, caller)
}

// CallerIsInternalService reports whether ctx names the internal service as
// its caller.
func CallerIsInternalService(ctx context.Context) bool {
	caller, named := ctx.Value(callerContextKey{}).(Caller)
	return named && caller.InternalService
}

// callerOf is the request's caller; false when the mounting server named none.
func callerOf(r *http.Request) (Caller, bool) {
	caller, named := r.Context().Value(callerContextKey{}).(Caller)
	return caller, named
}

// PrincipalFacts is what principal-store says about one principal.
type PrincipalFacts struct {
	Kind            string
	Disabled        bool
	IsAdministrator bool
}

// MailGrant is one grant-store grant on a mail account.
type MailGrant struct {
	Relation  string
	AccountID string
}

// ErrPrincipalUnknown is a principal the directory has no record of.
var ErrPrincipalUnknown = errors.New("no such principal")

// PeopleDirectory is what a person's access is read from: principal-store,
// grant-store and kanban-store, in the server mailstack runs in. Every method
// answers ErrPrincipalUnknown for a principal that does not exist, and any
// other error when it could not answer; an error is never "holds nothing".
type PeopleDirectory interface {
	Principal(ctx context.Context, principalID string) (PrincipalFacts, error)
	// MailGrants is every live grant the principal holds on mail_account
	// resources, directly or through a group.
	MailGrants(ctx context.Context, principalID string) ([]MailGrant, error)
	// MessagesVisibleThroughTickets answers, for each locator in order,
	// whether the principal may view a card that links it as an email entity.
	MessagesVisibleThroughTickets(ctx context.Context, principalID string, locators []string) ([]bool, error)
}

// Relations mailstack enforces, as grant-store serves them.
const (
	relationCanReadMail   = "can_read_mail"
	relationCanImportMail = "can_import_mail"
	// relationCanSendMail lets a person authorize a reply to leave from the
	// account. It includes nothing else: reading is its own grant.
	relationCanSendMail = "can_send_mail"
	resourceTypeMail    = "mail_account"
	entityTypeEmail     = "email"
)

// Error codes of a refused person.
const (
	errorCodePrincipalRefused        = "principal_refused"
	errorCodeMailAccountNotGranted   = "mail_account_not_granted"
	errorCodeRouteNotOpenToPrincipal = "route_not_open_to_principal"
	errorCodePrincipalAccessDown     = "principal_access_unavailable"
	errorCodeNoCaller                = "no_caller"
)

var principalIDPattern = regexp.MustCompile(`^principal_[0-9]{6,}$`)

// The principal kinds mail admits, as principal-store names them.
const (
	principalKindHuman   = "human"
	principalKindService = "service"
)

// accessRule says what a person needs to use a route. Every route declares
// one; routeFor refuses to register a route without it.
type accessRule int

const (
	// ruleServicesOnly: services and administrators. The default for
	// anything that is not about one account or one message.
	ruleServicesOnly accessRule = iota + 1
	// ruleReadAccount: can_read_mail on the account the route names.
	ruleReadAccount
	// ruleImportAccount: can_import_mail on the account the route names.
	ruleImportAccount
	// ruleReadMessage: can_read_mail on ?account=, or a ticket linking
	// "<account>:{id}".
	ruleReadMessage
	// ruleHandlerFilters: the handler applies the person's access itself,
	// because the answer is a list filtered to what they may see, or a
	// decision only a person or the internal service may take. A service
	// principal is refused.
	ruleHandlerFilters
	// ruleReadFiltered: a read whose handler narrows its answer to the
	// accounts the caller may read (and, for a person, the messages their
	// tickets show). The one handler-filtered rule a service principal
	// passes.
	ruleReadFiltered
)

// accountOfRoute says where a route names its account.
type accountOfRoute int

const (
	accountInQuery accountOfRoute = iota + 1 // ?account=
	accountInPath                            // {id} under /api/accounts/
)

// principalAccess is what one person may do, read for one request.
type principalAccess struct {
	principalID string
	// service is a service principal: grants only, no tickets, no
	// decisions, and never an administrator here.
	service       bool
	administrator bool
	readAccounts  map[string]bool
	importAccount map[string]bool
	sendAccount   map[string]bool
}

func (a *principalAccess) maySendFromAccount(accountID string) bool {
	return a.administrator || a.sendAccount[accountID]
}

func (a *principalAccess) mayReadAccount(accountID string) bool {
	return a.administrator || a.readAccounts[accountID] || a.importAccount[accountID]
}

// readableAccountIDs is every account whose mailbox the principal may read
// through a grant, sorted. Meaningless for an administrator, who reads all.
func (a *principalAccess) readableAccountIDs() []string {
	readable := map[string]bool{}
	for accountID := range a.readAccounts {
		readable[accountID] = true
	}
	for accountID := range a.importAccount {
		readable[accountID] = true
	}
	ids := make([]string, 0, len(readable))
	for accountID := range readable {
		ids = append(ids, accountID)
	}
	sort.Strings(ids)
	return ids
}

func (a *principalAccess) mayImportAccount(accountID string) bool {
	return a.administrator || a.importAccount[accountID]
}

type principalAccessKey struct{}

// principalAccessOfRequest is the person a request is for, or nil for a
// service.
func principalAccessOfRequest(r *http.Request) *principalAccess {
	access, _ := r.Context().Value(principalAccessKey{}).(*principalAccess)
	return access
}

// accessRefusal is a check that said no, or could not be made.
type accessRefusal struct {
	status int
	code   string
	err    error
}

func (e *accessRefusal) Error() string { return e.err.Error() }

func refusal(status int, code string, format string, args ...any) *accessRefusal {
	return &accessRefusal{status: status, code: code, err: fmt.Errorf(format, args...)}
}

// accessOfPrincipal reads what principalID may do, live.
func (s *Server) accessOfPrincipal(ctx context.Context, principalID string) (*principalAccess, *accessRefusal) {
	if !principalIDPattern.MatchString(principalID) {
		return nil, refusal(http.StatusForbidden, errorCodePrincipalRefused, "the caller %q is not a principal id", principalID)
	}
	people := s.people
	if people == nil {
		return nil, refusal(http.StatusServiceUnavailable, errorCodePrincipalAccessDown,
			"this mailstack was given no directory of people (principal-store, grant-store and kanban-store), so it serves only the internal service")
	}
	principal, err := people.Principal(ctx, principalID)
	switch {
	case errors.Is(err, ErrPrincipalUnknown):
		return nil, refusal(http.StatusForbidden, errorCodePrincipalRefused, "principal-store has no principal %s", principalID)
	case err != nil:
		return nil, refusal(http.StatusBadGateway, errorCodePrincipalAccessDown, "principal-store: %v", err)
	case principal.Kind != principalKindHuman && principal.Kind != principalKindService:
		return nil, refusal(http.StatusForbidden, errorCodePrincipalRefused, "principal %s is a %s, and only a person, or a service through its mail grants, reads mail", principalID, principal.Kind)
	case principal.Disabled:
		return nil, refusal(http.StatusForbidden, errorCodePrincipalRefused, "principal %s is disabled", principalID)
	}
	service := principal.Kind == principalKindService
	access := &principalAccess{principalID: principalID, service: service, administrator: principal.IsAdministrator && !service,
		readAccounts: map[string]bool{}, importAccount: map[string]bool{}, sendAccount: map[string]bool{}}
	if access.administrator {
		return access, nil
	}
	grants, err := people.MailGrants(ctx, principalID)
	switch {
	case errors.Is(err, ErrPrincipalUnknown):
		return nil, refusal(http.StatusForbidden, errorCodePrincipalRefused, "grant-store does not know principal %s", principalID)
	case err != nil:
		// Never read a failure as "holds nothing".
		return nil, refusal(http.StatusBadGateway, errorCodePrincipalAccessDown, "grant-store: %v", err)
	}
	for _, g := range grants {
		switch g.Relation {
		case relationCanReadMail:
			access.readAccounts[g.AccountID] = true
		case relationCanImportMail:
			access.importAccount[g.AccountID] = true
		case relationCanSendMail:
			access.sendAccount[g.AccountID] = true
		}
	}
	return access, nil
}

// visibleThroughTickets asks kanban-store which of locators the person sees
// through a ticket they may view, in one call.
func (s *Server) visibleThroughTickets(ctx context.Context, access *principalAccess, locators []string) (map[string]bool, *accessRefusal) {
	visible := map[string]bool{}
	// A ticket is how a person is shown a message; a service reads only
	// through its grants.
	if len(locators) == 0 || access.service {
		return visible, nil
	}
	answers, err := s.people.MessagesVisibleThroughTickets(ctx, access.principalID, locators)
	switch {
	case err != nil:
		return nil, refusal(http.StatusBadGateway, errorCodePrincipalAccessDown, "kanban-store: %v", err)
	case len(answers) != len(locators):
		return nil, refusal(http.StatusBadGateway, errorCodePrincipalAccessDown, "kanban-store answered %d results for %d messages", len(answers), len(locators))
	}
	for i, locator := range locators {
		visible[locator] = answers[i]
	}
	return visible, nil
}

// routeFor wraps a handler in the caller check and the person check its rule
// names.
// admitPrincipal is what routeFor decides for a principal: what it may do,
// or the refusal the route answers. messageID is the message a
// ruleReadMessage route names; route names the route in a refusal.
func (s *Server) admitPrincipal(ctx context.Context, principalID string, rule accessRule, accountID, messageID, route string) (*principalAccess, *accessRefusal) {
	access, refused := s.accessOfPrincipal(ctx, principalID)
	if refused != nil {
		return nil, refused
	}
	if access.service {
		return admitServicePrincipal(access, rule, accountID, route)
	}
	if access.administrator || rule == ruleHandlerFilters || rule == ruleReadFiltered {
		return access, nil
	}
	switch rule {
	case ruleServicesOnly:
		return nil, refusal(http.StatusForbidden, errorCodeRouteNotOpenToPrincipal, "%s serves services and administrators, not %s", route, principalID)
	case ruleReadAccount:
		if !access.mayReadAccount(accountID) {
			return nil, refusal(http.StatusForbidden, errorCodeMailAccountNotGranted, "%s holds no %s on mail account %q", principalID, relationCanReadMail, accountID)
		}
	case ruleImportAccount:
		if !access.mayImportAccount(accountID) {
			return nil, refusal(http.StatusForbidden, errorCodeMailAccountNotGranted, "%s holds no %s on mail account %q", principalID, relationCanImportMail, accountID)
		}
	case ruleReadMessage:
		if !access.mayReadAccount(accountID) {
			locator := accountID + ":" + messageID
			visible, refused := s.visibleThroughTickets(ctx, access, []string{locator})
			if refused != nil {
				return nil, refused
			}
			if !visible[locator] {
				// The same answer as a message that does not exist, so a
				// person cannot learn which ids are real.
				return nil, refusal(http.StatusNotFound, errorCodeMessageNotFound, "no message %s that %s may read", locator, principalID)
			}
		}
	default:
		panic(fmt.Sprintf("mailstack: unknown access rule %d", rule))
	}
	return access, nil
}

// admitServicePrincipal is admitPrincipal for a service principal: a read of
// an account it holds a grant on, an import or mailbox change on an account
// it holds can_import_mail on, or a read whose handler narrows the answer to
// such accounts. Nothing else, administrator or not.
func admitServicePrincipal(access *principalAccess, rule accessRule, accountID, route string) (*principalAccess, *accessRefusal) {
	switch rule {
	case ruleReadFiltered:
		return access, nil
	case ruleReadAccount, ruleReadMessage:
		if !access.mayReadAccount(accountID) {
			return nil, refusal(http.StatusForbidden, errorCodeMailAccountNotGranted, "service %s holds no %s on mail account %q", access.principalID, relationCanReadMail, accountID)
		}
		return access, nil
	case ruleImportAccount:
		if !access.mayImportAccount(accountID) {
			return nil, refusal(http.StatusForbidden, errorCodeMailAccountNotGranted, "service %s holds no %s on mail account %q", access.principalID, relationCanImportMail, accountID)
		}
		return access, nil
	case ruleServicesOnly, ruleHandlerFilters:
		return nil, refusal(http.StatusForbidden, errorCodeRouteNotOpenToPrincipal, "%s is not open to a service principal (%s): a service reaches mail through its grants, and no grant opens this route", route, access.principalID)
	default:
		panic(fmt.Sprintf("mailstack: unknown access rule %d", rule))
	}
}

func (s *Server) routeFor(rule accessRule, account accountOfRoute, next http.HandlerFunc) http.Handler {
	if rule == 0 {
		panic("mailstack: a route must declare who may use it")
	}
	if (rule == ruleReadAccount || rule == ruleImportAccount || rule == ruleReadMessage) && account == 0 {
		panic("mailstack: a route checked against an account must say where it names the account")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		caller, named := callerOf(r)
		if !named || (!caller.InternalService && caller.PrincipalID == "") {
			// The mounting server lets nothing through without verifying who
			// it is from, so this is a wiring mistake; serving it would serve
			// everything.
			writeCodedError(w, http.StatusUnauthorized, errorCodeNoCaller,
				errors.New("no caller: mailstack answers a principal or the internal service, as the server it runs in verified them"))
			return
		}
		if caller.InternalService {
			next(w, r)
			return
		}
		accountID := r.URL.Query().Get("account")
		if account == accountInPath {
			accountID = r.PathValue("id")
		}
		access, refused := s.admitPrincipal(r.Context(), caller.PrincipalID, rule, accountID, r.PathValue("id"), r.Method+" "+r.Pattern)
		if refused != nil {
			writeCodedError(w, refused.status, refused.code, refused)
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), principalAccessKey{}, access))
		next(w, r)
	})
}
