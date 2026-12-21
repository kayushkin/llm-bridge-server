package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/access/grantcheck"
	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	"github.com/kayushkin/llm-bridge-server/internal/inprocesshttp"
	"github.com/kayushkin/llm-bridge-server/internal/mail"
	"github.com/kayushkin/llm-bridge-server/internal/mail/ticketmail"
	issuesapi "github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/api"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/modeloperations"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/workrequests"
	"github.com/kayushkin/llm-bridge/msg"
)

func (s *Server) workAgentTarget(ctx context.Context, caller requestcaller.Caller, options workrequests.AgentOptions) (workrequests.AgentTarget, error) {
	var target workrequests.AgentTarget
	if s.agentStore == nil || s.harnessStore == nil || s.oneShotRouter == nil || s.grantChecker == nil {
		return target, errors.New("agent dispatch is not configured")
	}
	agent, err := s.agentStore.GetAgent(options.AgentID)
	if err != nil {
		return target, err
	}
	route, err := s.oneShotRouter.Resolve(options.ModelID)
	if err != nil {
		return target, err
	}
	if !agent.Enabled || route.Role != "" || len(route.Candidates) != 1 || route.Candidates[0].ModelID != options.ModelID {
		return target, errors.New("an enabled agent and exact model id are required")
	}
	provider := route.Candidates[0].Provider
	instance, err := s.harnessStore.GetInstanceWithMachine(s.oneShotRouter.InstanceByProvider()[provider])
	if err != nil {
		return target, err
	}
	if !instance.Enabled || instance.HarnessType != msg.HarnessDevin || instance.Machine.Transport != msg.TransportLocal {
		return target, errors.New("model requires an enabled local Devin one-shot instance")
	}
	subject := grantcheck.SubjectOfCaller(caller)
	dispatch, err := s.grantChecker.DispatchGrantsOf(ctx, subject)
	if err != nil {
		return target, err
	}
	allowed, err := s.grantChecker.GrantedResourcesOf(ctx, subject, "can_run_as", "agent")
	if err != nil {
		return target, err
	}
	if !dispatch.Permits(instance.ID, instance.MachineID) || !allowed.Permits(strconv.FormatInt(agent.ID, 10)) {
		return target, &modeloperations.Refusal{Status: http.StatusForbidden, Code: "not_granted", Message: "agent or instance not granted"}
	}
	return workrequests.AgentTarget{InstanceID: instance.ID, Provider: provider, Role: agent.Role}, nil
}

func (s *Server) workAgentSource(ctx context.Context, caller requestcaller.Caller, current workrequests.Revision, options workrequests.AgentOptions) (workrequests.AgentSource, error) {
	var source workrequests.AgentSource
	issues, mailbox := s.kanbanStore.Load(), s.mailstack.Load()
	if issues == nil || mailbox == nil {
		return source, errors.New("ticket review needs issues and mail")
	}
	identity := issuesapi.Caller{PrincipalID: caller.PrincipalID}
	board, err := issues.api.Board(identity, options.BoardID)
	if err != nil {
		return source, err
	}
	if board.Archived {
		return source, errors.New("board is archived")
	}
	settings, err := issues.api.BoardClassification(identity, board.ID)
	if err != nil {
		return source, err
	}
	source.Board = *settings
	if issues.messageTriggersEnabled {
		triggers, err := issues.store.ListMessageTriggers(board.ID, true)
		if err != nil {
			return source, err
		}
		if len(triggers) != 0 {
			return source, errors.New("review would run board message triggers")
		}
	}
	person := mail.Caller{PrincipalID: caller.PrincipalID}
	if current.IssueID == "" {
		column, err := issues.store.GetColumn(options.ColumnID)
		if err != nil {
			return source, err
		}
		if column.BoardID != board.ID || column.AutoStatus != nil && *column.AutoStatus != "open" ||
			column.LifecycleState != nil && *column.LifecycleState != model.TicketLifecycleNew && *column.LifecycleState != model.TicketLifecycleOpen {
			return source, errors.New("choose an intake column on the selected board")
		}
		row, err := mailbox.UnmatchedInbound(ctx, person, options.IntakeID)
		if err != nil {
			return source, err
		}
		message, err := mailbox.ReadMessageAs(ctx, person, row.AccountID, "", row.MessageID)
		if err != nil {
			return source, err
		}
		if message.Meta.Subject == "" || message.Meta.From.Email == "" || message.BodyText == "" {
			return source, errors.New("opening a ticket needs the sender, subject and plain-text body")
		}
		source.Source = msg.ClassificationSourceSnapshot{Subject: message.Meta.Subject, Body: message.BodyText, Sender: message.Meta.From.Email,
			ReceivedAt: &message.Meta.Date, SourceRevision: strconv.FormatInt(row.LastRevision, 10)}
		return source, nil
	}
	source.Source, err = s.workTicketThread(ctx, person, issues, current.IssueID, board.ID)
	return source, err
}

func (s *Server) workTicketThread(ctx context.Context, caller mail.Caller, issues *kanbanStoreHandlers, cardID, boardID string) (msg.ClassificationSourceSnapshot, error) {
	var source msg.ClassificationSourceSnapshot
	items, err := loaded(&s.referenceReadable.issueItems, "issues")
	if err != nil {
		return source, err
	}
	item, err := items.GetItem(cardID)
	if err != nil {
		return source, err
	}
	if item.HeldAt != nil || item.Status != "open" || item.AutoHoldAtUSD != nil {
		return source, errors.New("agent review requires an open, unheld ticket without a session spend cap")
	}
	if _, err := issues.store.GetTicket(cardID); err != nil {
		return source, err
	}
	states, err := issues.store.TicketPlacementStates(cardID)
	if err != nil {
		return source, err
	}
	if len(states) != 1 || states[0].BoardID != boardID || states[0].LifecycleState != nil &&
		(*states[0].LifecycleState == model.TicketLifecycleClosed || *states[0].LifecycleState == model.TicketLifecycleResolved) {
		return source, errors.New("review requires an active ticket on just the selected board")
	}
	links, err := issues.api.CardLinks(issuesapi.Caller{PrincipalID: caller.PrincipalID}, cardID)
	if err != nil {
		return source, err
	}
	var messages []msg.ClassificationSourceSnapshot
	for _, link := range links {
		if link.EntityType != "email" {
			continue
		}
		account, id, ok := strings.Cut(link.EntityRef, ":")
		if !ok {
			return source, fmt.Errorf("invalid email link %s", link.ID)
		}
		message, err := s.mailstack.Load().ReadMessageAs(ctx, caller, account, "", id)
		if err != nil {
			return source, err
		}
		if message.BodyText == "" {
			return source, fmt.Errorf("email link %s has no plain-text body", link.ID)
		}
		messages = append(messages, msg.ClassificationSourceSnapshot{
			Subject: message.Meta.Subject, Sender: message.Meta.From.Email, ReceivedAt: &message.Meta.Date, Body: message.BodyText,
		})
	}
	if len(messages) == 0 {
		return source, errors.New("ticket has no linked emails")
	}
	thread, err := json.Marshal(messages)
	if err != nil {
		return source, err
	}
	return msg.ClassificationSourceSnapshot{Subject: item.Title, Body: item.Body,
		SourceRevision: item.UpdatedAt.Format(time.RFC3339Nano), ModelContext: string(thread)}, nil
}

// Use the same caller, routing, validation and event history as a desk edit.
func workWrite(ctx context.Context, handler http.HandlerFunc, method, path string, body, result any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, method, inprocesshttp.BaseURL+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := inprocesshttp.Client(handler).Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusCreated {
		detail, err := io.ReadAll(response.Body)
		if err != nil {
			return err
		}
		return fmt.Errorf("%s %s: %s %s", method, path, response.Status, detail)
	}
	return json.NewDecoder(response.Body).Decode(result)
}

func (s *Server) openWorkTicket(ctx context.Context, caller requestcaller.Caller, result workrequests.AgentResult) (string, error) {
	row, err := s.mailstack.Load().UnmatchedInbound(ctx, mail.Caller{PrincipalID: caller.PrincipalID}, result.IntakeID)
	if err != nil {
		return "", err
	}
	source := result.Decision.Source
	if source.SourceRevision != strconv.FormatInt(row.LastRevision, 10) {
		return "", errors.New("intake changed before opening")
	}
	directory, err := loaded(&s.referenceReadable.principals, "principals")
	if err != nil {
		return "", err
	}
	requester, err := directory.ResolveContact(ctx, source.Sender, "")
	if err != nil {
		return "", err
	}
	create := model.CreateCardRequest{ColumnID: result.ColumnID, Title: source.Subject, Body: &source.Body, Tags: []string{"email"}}
	var card model.CardView
	if err := workWrite(ctx, s.handleIssuesAsCaller, http.MethodPost, "/issues/boards/"+url.PathEscape(result.BoardID)+"/cards", create, &card); err != nil {
		return "", err
	}
	if card.Placement == nil || card.Placement.CardID == "" {
		return "", errors.New("card creation returned no placement")
	}
	id := card.Placement.CardID
	if card.AutoStatusError != "" {
		return id, fmt.Errorf("card %s: %s", id, card.AutoStatusError)
	}
	ticket := model.TicketWriteRequest{RequesterPrincipalID: requester.Contact.ID, Channel: string(model.TicketChannelEmail),
		SourceEntityType: "email", SourceEntityRef: row.Locator}
	var view model.TicketView
	if err := workWrite(ctx, s.handleIssuesAsCaller, http.MethodPut, "/issues/cards/"+url.PathEscape(id)+"/ticket", ticket, &view); err != nil {
		return id, err
	}
	if view.Ticket == nil || view.Ticket.CardID != id || view.Ticket.SourceEntityRef != row.Locator {
		return id, errors.New("ticket does not match the intake message")
	}
	link := ticketmail.IntakeLinkRequest{CardID: id, Reason: result.RequestID}
	var linked ticketmail.IntakeMessageResponse
	err = workWrite(ctx, s.handleMailstackAsCaller, http.MethodPost, "/mail/api/ticket-intake/messages/"+url.PathEscape(row.ID)+"/link", link, &linked)
	if err == nil && (linked.Message.State != ticketmail.IntakeLinked || linked.Message.CardID != id) {
		return id, errors.New("intake did not link the message to the new ticket")
	}
	return id, err
}

func (s *Server) applyWorkAgentResult(ctx context.Context, caller requestcaller.Caller, result workrequests.AgentResult) (workrequests.AgentReceipt, error) {
	applied := workrequests.AgentReceipt{IssueID: result.IssueID}
	if applied.IssueID == "" {
		id, err := s.openWorkTicket(ctx, caller, result)
		applied.IssueID = id
		if err != nil {
			return applied, err
		}
	}
	issues := s.kanbanStore.Load()
	if result.Decision != nil {
		result.Decision.CardID = applied.IssueID
		decision, _, err := issues.api.PublishClassificationDecision(issuesapi.Caller{InternalService: true}, *result.Decision)
		if err != nil {
			return applied, err
		}
		applied.DecisionID = decision.ID
	}
	events, err := issues.store.ListCardEvents(applied.IssueID, result.BoardID)
	if err != nil {
		return applied, err
	}
	if len(events) == 0 {
		return applied, errors.New("ticket has no clock history")
	}
	request := model.CreateCardNoteRequest{BoardID: result.BoardID, Body: result.Summary, Kind: "summary",
		Visibility: model.NoteVisibilityInternal, Actor: fmt.Sprintf("agent:%d", result.AgentID), ClockState: events[len(events)-1].ClockState}
	var note model.CardNote
	err = workWrite(ctx, s.handleIssuesAsCaller, http.MethodPost, "/issues/cards/"+url.PathEscape(applied.IssueID)+"/notes", request, &note)
	applied.NoteID = note.ID
	return applied, err
}
