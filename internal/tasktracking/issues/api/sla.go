package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/db"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/issuecontent"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/slatiming"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/timeaccounting"
)

// Contractual SLA: how a ticket stands against the policy its board had
// published when the ticket was opened there.
//
// Three things decide whether anything here is computed, and all three
// default to nothing:
//
//  1. The server's switch (SLA.Enabled). Off, every SLA route but the read
//     of a board's policy answers 503 `sla_off`.
//  2. A published revision. A board has no SLA until a person who
//     administers it publishes one, and a ticket opened before that, or
//     while the policy was withdrawn, is never governed.
//  3. A target. A ticket whose priority the governing revision promises
//     nothing gets no deadline: `no_target`, with the reason.
//
// Nothing here writes to a card, an event, an assignment or a ticket, and
// nothing here stores a deadline. Every answer is worked out at the read
// from four owners, each asked for what it owns and joined by its own id:
// the ticket and its placement (this store), the card's events (this
// store), the card's priority (the issue's content) and, for an export, who
// may view the board (principal-store and grant-store).
//
// Which revision governs is derived, not stored: the newest publication at
// or before the moment the card was both a ticket and on the board. A
// publication is never changed or deleted, so that answer never changes, and
// a new publication moves no deadline that already exists.

// SLA is the server's switch for contractual SLA.
type SLA struct {
	// Enabled is read at each request.
	Enabled func() bool
	// SettingName is what an operator turns on, named in the refusal.
	SettingName string
}

// SetSLA gives the API the server's switch. Until it is called the SLA
// routes answer 503.
func (a *API) SetSLA(sla SLA) {
	if sla.Enabled == nil {
		panic("issues: SetSLA needs Enabled; leave it uncalled to keep SLA off")
	}
	a.sla = &sla
}

func (a *API) slaEnabled() bool {
	return a.sla != nil && a.sla.Enabled()
}

func (a *API) slaSettingName() string {
	if a.sla != nil && a.sla.SettingName != "" {
		return a.sla.SettingName
	}
	return "the server's SLA setting"
}

// requireSLA answers 503 when the server's switch is off.
func (a *API) requireSLA(w http.ResponseWriter) bool {
	if a.slaEnabled() {
		return true
	}
	writeCoded(w, http.StatusServiceUnavailable, "sla_off",
		"contractual SLA is off on this server; an administrator turns on "+a.slaSettingName())
	return false
}

// WaitForSLAExports returns when every export job this process started has
// ended. A test calls it instead of polling.
func (a *API) WaitForSLAExports() { a.slaExportsInFlight.Wait() }

// slaSourceError marks a failure of an owner the SLA reads from that is not
// this store's own database: the card content. Its message is the owner's.
type slaSourceError struct{ err error }

func (e *slaSourceError) Error() string { return e.err.Error() }
func (e *slaSourceError) Unwrap() error { return e.err }

// writeSLAReadError answers a failed SLA read: 502 with the owner's own
// words when an owner could not answer, 500 for this store's own failure.
func writeSLAReadError(w http.ResponseWriter, err error) {
	var source *slaSourceError
	if errors.As(err, &source) {
		writeCoded(w, http.StatusBadGateway, "sla_source_unavailable", err.Error())
		return
	}
	writeError(w, http.StatusInternalServerError, err.Error())
}

// ============================ One board's rules ============================

// slaBoardReading is what every ticket of one board is judged by, read once
// for a request.
type slaBoardReading struct {
	boardID string
	// policyID is empty for a board with no policy.
	policyID string
	// publications is the policy's history, oldest first.
	publications []model.SLAPolicyPublication
	revisions    map[string]*model.SLAPolicyRevision
	calendars    map[string]*slatiming.Calendar
	// ladder and hours are the board's own operational timing, read beside
	// the SLA and never mixed into it.
	ladder *model.PriorityLadder
	hours  *model.BusinessHours
}

func (a *API) readSLABoard(boardID string) (*slaBoardReading, error) {
	reading := &slaBoardReading{boardID: boardID, revisions: map[string]*model.SLAPolicyRevision{}, calendars: map[string]*slatiming.Calendar{}}
	board, err := a.store.GetBoard(boardID)
	if err != nil {
		return nil, err
	}
	reading.hours = board.BusinessHours
	if reading.ladder, err = a.store.GetPriorityLadder(boardID); err != nil {
		return nil, err
	}
	policy, err := a.store.SLAPolicyOfBoard(boardID)
	if err != nil {
		return nil, err
	}
	if policy != nil {
		reading.policyID = policy.ID
	}
	if reading.publications, err = a.store.SLAPublicationsOfBoard(boardID); err != nil {
		return nil, err
	}
	return reading, nil
}

// governingPublication is the publication in force at openedAt: the newest
// at or before it. It is nil when there was none or the newest was a
// withdrawal.
func (reading *slaBoardReading) governingPublication(openedAt time.Time) *model.SLAPolicyPublication {
	var governing *model.SLAPolicyPublication
	for index := range reading.publications {
		if reading.publications[index].CreatedAt.After(openedAt) {
			break
		}
		governing = &reading.publications[index]
	}
	if governing == nil || governing.Withdrawn() {
		return nil
	}
	return governing
}

// revisionAndCalendar reads a revision and compiles its calendar, once.
func (a *API) revisionAndCalendar(reading *slaBoardReading, revisionID string) (*model.SLAPolicyRevision, *slatiming.Calendar, error) {
	if revision, read := reading.revisions[revisionID]; read {
		return revision, reading.calendars[revisionID], nil
	}
	revision, err := a.store.GetSLAPolicyRevisionByID(revisionID)
	if err != nil {
		return nil, nil, fmt.Errorf("reading %s: %w", revisionID, err)
	}
	calendar, err := slatiming.CompileCalendar(revision.Definition.Calendar)
	if err != nil {
		// A stored definition was valid when it was written, so this is the
		// zone database having lost its zone. No deadline is made up.
		return nil, nil, fmt.Errorf("%s cannot be read: %w", revisionID, err)
	}
	reading.revisions[revisionID], reading.calendars[revisionID] = revision, calendar
	return revision, calendar, nil
}

// ============================ One ticket's standing ============================

// The most card ids one query to an owner names.
const slaOwnerBatchSize = 1000

// slaStartOf is when the requester's wait began: when the record the ticket
// came from arrived on the card, if the log has that and it was not after
// the ticket was opened; otherwise when the ticket was opened.
func slaStartOf(ticket db.SLATicketOnBoard, events []model.CardEvent) (startedAt time.Time, evidence model.SLAStartEvidenceKind, eventID string) {
	if ticket.Ticket.SourceEntityType != "" && ticket.Ticket.SourceEntityRef != "" {
		var source *model.CardEvent
		for index := range events {
			event := &events[index]
			if len(event.Detail) == 0 {
				continue
			}
			var link struct {
				EntityType string `json:"entity_type"`
				EntityRef  string `json:"entity_ref"`
			}
			if json.Unmarshal(event.Detail, &link) != nil || link.EntityType != ticket.Ticket.SourceEntityType || link.EntityRef != ticket.Ticket.SourceEntityRef {
				continue
			}
			if source == nil || event.OccurredAt.Before(source.OccurredAt) {
				source = event
			}
		}
		if source != nil && !source.OccurredAt.After(ticket.OpenedAt) {
			return source.OccurredAt, model.SLAStartFromSourceEvent, source.ID
		}
	}
	return ticket.OpenedAt, model.SLAStartFromTicketOpened, ""
}

// ticketSLAOf is how one ticket stands at asOf. item is the card's content,
// nil when the issue's content has none for it.
func (a *API) ticketSLAOf(reading *slaBoardReading, ticket db.SLATicketOnBoard, events []model.CardEvent, item issuecontent.Item, asOf time.Time) (model.TicketSLA, error) {
	standing := model.TicketSLA{
		CardID: ticket.Ticket.CardID, BoardID: ticket.BoardID,
		RequesterPrincipalID: ticket.Ticket.RequesterPrincipalID, Channel: ticket.Ticket.Channel,
		OpenedAt: ticket.OpenedAt,
	}
	for _, event := range events {
		if standing.EventsRecordedThrough == nil || event.RecordedAt.After(*standing.EventsRecordedThrough) {
			recorded := event.RecordedAt
			standing.EventsRecordedThrough = &recorded
		}
	}
	var priority *int
	noPriorityReason := model.SLANoTargetCardContentMissing
	if item != nil {
		noPriorityReason = model.SLANoTargetCardUnranked
		if value := model.PriorityOfNoteboardItem(item); value != model.UnsetPriorityValue {
			priority = &value
		}
	}

	// The board's own timing, which is not the SLA.
	var level *model.BoardPriorityLevel
	if priority != nil && reading.ladder != nil {
		level = reading.ladder.LevelFor(*priority)
	}
	summary, _ := timeaccounting.Compute(timeaccounting.Input{Events: events, Level: level, Hours: reading.hours, Now: asOf})
	standing.Operational = &model.SLAOperationalTiming{
		ClockState: summary.ClockState, ElapsedSeconds: summary.ElapsedSeconds, BudgetClockSeconds: summary.BudgetClockSeconds,
		WaitingSeconds: summary.WaitingSeconds, LoggedSeconds: summary.LoggedSeconds,
		BudgetSeconds: summary.BudgetSeconds, OverBudget: summary.OverBudget,
	}

	publication := reading.governingPublication(ticket.OpenedAt)
	if publication == nil {
		standing.NotGovernedReason = model.SLANotGovernedNoPolicyPublished
		return standing, nil
	}
	revision, calendar, err := a.revisionAndCalendar(reading, publication.RevisionID)
	if err != nil {
		return standing, err
	}
	standing.Governed = true
	standing.PolicyRevisionID, standing.PolicyRevision, standing.PublicationID = revision.ID, revision.Revision, publication.ID
	startedAt, startEvidence, startEventID := slaStartOf(ticket, events)
	standing.StartedAt, standing.StartEvidence, standing.StartEventID = &startedAt, startEvidence, startEventID
	standing.PriorityValue = priority

	result := slatiming.Compute(slatiming.Input{
		Definition: revision.Definition, Calendar: calendar, BoardID: ticket.BoardID, Events: events,
		StartedAt: startedAt, StartEventID: startEventID, RequesterPrincipalID: ticket.Ticket.RequesterPrincipalID,
		PriorityValue: priority, NoPriorityReason: noPriorityReason, Now: asOf,
	})
	standing.FirstResponse, standing.Resolution = &result.FirstResponse, &result.Resolution
	standing.EarlierResolutionCycles, standing.ReopenCount, standing.EvidenceGaps = result.EarlierResolutionCycles, result.ReopenCount, result.EvidenceGaps
	return standing, nil
}

// ticketSLAsOf is how each of the tickets stands at asOf, in the order
// given. The events and the content of all of them are read in batches, so
// a report costs a handful of queries whatever its size.
func (a *API) ticketSLAsOf(reading *slaBoardReading, tickets []db.SLATicketOnBoard, asOf time.Time) ([]model.TicketSLA, error) {
	eventsOfCard := map[string][]model.CardEvent{}
	itemOfCard := map[string]issuecontent.Item{}
	for start := 0; start < len(tickets); start += slaOwnerBatchSize {
		end := min(start+slaOwnerBatchSize, len(tickets))
		cardIDs := make([]string, 0, end-start)
		for _, ticket := range tickets[start:end] {
			cardIDs = append(cardIDs, ticket.Ticket.CardID)
		}
		events, err := a.store.ListCardEventsForCards(cardIDs, reading.boardID)
		if err != nil {
			return nil, err
		}
		for cardID, cardEvents := range events {
			eventsOfCard[cardID] = cardEvents
		}
		items, err := a.issueContent.GetItems(cardIDs)
		if err != nil {
			return nil, &slaSourceError{fmt.Errorf("reading card content: %w", err)}
		}
		if len(items) != len(cardIDs) {
			return nil, &slaSourceError{fmt.Errorf("reading card content: %d answers for %d cards", len(items), len(cardIDs))}
		}
		for index, item := range items {
			itemOfCard[cardIDs[index]] = item
		}
	}
	standings := make([]model.TicketSLA, 0, len(tickets))
	for _, ticket := range tickets {
		standing, err := a.ticketSLAOf(reading, ticket, eventsOfCard[ticket.Ticket.CardID], itemOfCard[ticket.Ticket.CardID], asOf)
		if err != nil {
			return nil, err
		}
		standings = append(standings, standing)
	}
	return standings, nil
}

// ============================ Reports ============================

func newSLAReportTotals() model.SLAReportTotals {
	totals := model.SLAReportTotals{FirstResponse: map[model.SLAMilestoneState]int{}, Resolution: map[model.SLAMilestoneState]int{}}
	for _, state := range model.SLAMilestoneStates {
		totals.FirstResponse[state], totals.Resolution[state] = 0, 0
	}
	return totals
}

// slaReportOf totals the standings of a whole window and says what they were
// computed from.
func slaReportOf(reading *slaBoardReading, window model.SLAWindow, asOf time.Time, standings []model.TicketSLA) model.SLAReport {
	report := model.SLAReport{
		Provenance: model.SLAReportProvenance{BoardID: reading.boardID, AsOf: asOf, Window: window, PolicyID: reading.policyID, PolicyRevisionIDs: []string{}},
		Totals:     newSLAReportTotals(), Tickets: standings,
	}
	revisionIDs := map[string]bool{}
	for _, standing := range standings {
		report.Totals.Tickets++
		if recorded := standing.EventsRecordedThrough; recorded != nil &&
			(report.Provenance.EventsRecordedThrough == nil || recorded.After(*report.Provenance.EventsRecordedThrough)) {
			through := *recorded
			report.Provenance.EventsRecordedThrough = &through
		}
		if !standing.Governed {
			report.Totals.NotGoverned++
			continue
		}
		report.Totals.Governed++
		revisionIDs[standing.PolicyRevisionID] = true
		report.Totals.FirstResponse[standing.FirstResponse.State]++
		report.Totals.Resolution[standing.Resolution.State]++
		if standing.ReopenCount > 0 {
			report.Totals.Reopened++
		}
		if len(standing.EvidenceGaps) > 0 {
			report.Totals.WithEvidenceGaps++
		}
	}
	for revisionID := range revisionIDs {
		report.Provenance.PolicyRevisionIDs = append(report.Provenance.PolicyRevisionIDs, revisionID)
	}
	sort.Strings(report.Provenance.PolicyRevisionIDs)
	return report
}

// errSLAWindowTooLarge is a window holding more tickets than its reader
// takes.
type errSLAWindowTooLarge struct{ tickets, maximum int }

func (e *errSLAWindowTooLarge) Error() string {
	return fmt.Sprintf("the window holds %d tickets and at most %d are read at once; narrow opened_from and opened_to", e.tickets, e.maximum)
}

// slaReportOfWindow reads every ticket the board opened in the window, at
// most maximumTickets of them, and reports how each stands at asOf.
func (a *API) slaReportOfWindow(boardID string, window model.SLAWindow, maximumTickets int, asOf time.Time) (*model.SLAReport, error) {
	reading, err := a.readSLABoard(boardID)
	if err != nil {
		return nil, err
	}
	count, err := a.store.CountSLATicketsOfBoard(boardID, window.From, window.To)
	if err != nil {
		return nil, err
	}
	if count > maximumTickets {
		return nil, &errSLAWindowTooLarge{count, maximumTickets}
	}
	tickets, err := a.store.ListSLATicketsOfBoard(boardID, window.From, window.To, maximumTickets)
	if err != nil {
		return nil, err
	}
	standings, err := a.ticketSLAsOf(reading, tickets, asOf)
	if err != nil {
		return nil, err
	}
	report := slaReportOf(reading, window, asOf, standings)
	return &report, nil
}

// ============================ Exports ============================

// startSLAExport runs an export job in this process, apart from the request
// that asked for it.
func (a *API) startSLAExport(exportID string) {
	a.slaExportsInFlight.Add(1)
	go func() {
		defer a.slaExportsInFlight.Done()
		defer func() {
			if recovered := recover(); recovered != nil {
				log.Printf("[issues-sla] ERROR export %s panicked: %v", exportID, recovered)
				a.failSLAExport(exportID, model.SLAExportSourceUnavailable, fmt.Sprintf("the export stopped on a fault in this server: %v", recovered))
			}
		}()
		a.runSLAExport(exportID)
	}()
}

func (a *API) failSLAExport(exportID string, code model.SLAExportErrorCode, detail string) {
	if _, _, err := a.store.FailSLAExport(exportID, code, detail); err != nil {
		log.Printf("[issues-sla] ERROR export %s failed (%s: %s) and that could not be recorded: %v", exportID, code, detail, err)
	}
}

// slaExportAuthority says whether the person who asked for an export may
// view the board now. It is asked when the rows are collected, not when the
// job was accepted: a grant taken away in between takes the export with it.
func (a *API) slaExportAuthority(requestedBy, boardID string) (code model.SLAExportErrorCode, detail string) {
	access, administrator, refusal := a.boardAccessOfPrincipal(requestedBy)
	switch {
	case refusal != nil && refusal.status == http.StatusBadGateway:
		return model.SLAExportAuthorityUnknown, refusal.message
	case refusal != nil:
		return model.SLAExportRefusedAuthority, refusal.message
	case administrator:
		return "", ""
	case access.LevelOn(boardID) < BoardAccessView:
		return model.SLAExportRefusedAuthority, fmt.Sprintf("%s may not view board %s", requestedBy, boardID)
	}
	return "", ""
}

// runSLAExport collects and stores one job's content. Every way it can end
// is written to the job.
func (a *API) runSLAExport(exportID string) {
	export, started, err := a.store.StartSLAExport(exportID)
	if err != nil {
		log.Printf("[issues-sla] ERROR export %s could not be started: %v", exportID, err)
		return
	}
	if !started {
		return
	}
	if !a.slaEnabled() {
		a.failSLAExport(exportID, model.SLAExportSwitchedOff, "contractual SLA was switched off on this server before the rows were collected")
		return
	}
	if _, err := a.store.GetBoard(export.BoardID); err != nil {
		a.failSLAExport(exportID, model.SLAExportSourceUnavailable, fmt.Sprintf("reading board %s: %v", export.BoardID, err))
		return
	}
	if code, detail := a.slaExportAuthority(export.RequestedBy, export.BoardID); code != "" {
		a.failSLAExport(exportID, code, detail)
		return
	}
	report, err := a.slaReportOfWindow(export.BoardID, export.Window, model.MaximumSLAExportTickets, a.clock().UTC())
	var tooLarge *errSLAWindowTooLarge
	switch {
	case errors.As(err, &tooLarge):
		a.failSLAExport(exportID, model.SLAExportTooManyTickets, err.Error())
		return
	case err != nil:
		a.failSLAExport(exportID, model.SLAExportSourceUnavailable, err.Error())
		return
	}
	content, err := slaExportContent(export.Format, report)
	if err != nil {
		a.failSLAExport(exportID, model.SLAExportSourceUnavailable, "writing the content: "+err.Error())
		return
	}
	digest := sha256.Sum256(content)
	if _, _, err := a.store.CompleteSLAExport(exportID, report.Provenance, len(report.Tickets), content, hex.EncodeToString(digest[:])); err != nil {
		a.failSLAExport(exportID, model.SLAExportSourceUnavailable, "storing the content: "+err.Error())
	}
}

// slaExportAsRead is a job as a reader sees it now. One still unfinished
// past the time a job may take did not survive whatever ran it, and is
// failed by the read that finds it so.
func (a *API) slaExportAsRead(export *model.SLAExport) (*model.SLAExport, error) {
	unfinished := export.State == model.SLAExportQueued || export.State == model.SLAExportRunning
	if !unfinished || a.clock().Sub(export.CreatedAt) <= model.MaximumSLAExportRunSeconds*time.Second {
		return export, nil
	}
	failed, _, err := a.store.FailSLAExport(export.ID, model.SLAExportInterrupted,
		fmt.Sprintf("the export did not finish within %d seconds; ask for it again", model.MaximumSLAExportRunSeconds))
	return failed, err
}

func slaExportContent(format model.SLAExportFormat, report *model.SLAReport) ([]byte, error) {
	switch format {
	case model.SLAExportFormatJSON:
		return json.Marshal(report)
	case model.SLAExportFormatCSV:
		return slaReportAsCSV(report)
	}
	return nil, fmt.Errorf("format %q is not one an export is written as", format)
}

// slaExportCSVColumns are the columns of an export written as CSV, in order.
// A row is ids, states, times and counts: never a card's title or body, a
// name or an address.
var slaExportCSVColumns = []string{
	"card_id", "board_id", "requester_principal_id", "channel", "opened_at",
	"governed", "not_governed_reason", "policy_revision_id", "policy_revision", "publication_id",
	"started_at", "start_evidence", "start_event_id", "priority_value",
	"first_response_state", "first_response_no_target_reason", "first_response_target_seconds", "first_response_counted_seconds",
	"first_response_due_at", "first_response_reached_at", "first_response_reached_by_event_id",
	"resolution_state", "resolution_no_target_reason", "resolution_cycle", "resolution_target_seconds", "resolution_counted_seconds",
	"resolution_due_at", "resolution_reached_at", "resolution_reached_by_event_id", "resolution_paused_since", "resolution_pause_reasons",
	"reopen_count", "earlier_resolution_cycle_states", "evidence_gaps", "events_recorded_through",
	"operational_clock_state", "operational_elapsed_seconds", "operational_budget_clock_seconds", "operational_waiting_seconds",
	"operational_logged_seconds", "operational_budget_seconds", "operational_over_budget",
}

func slaReportAsCSV(report *model.SLAReport) ([]byte, error) {
	timeOf := func(at *time.Time) string {
		if at == nil {
			return ""
		}
		return at.UTC().Format(time.RFC3339Nano)
	}
	secondsOf := func(seconds float64) string { return strconv.FormatFloat(seconds, 'f', -1, 64) }
	targetOf := func(seconds *int64) string {
		if seconds == nil {
			return ""
		}
		return strconv.FormatInt(*seconds, 10)
	}
	var buffer bytes.Buffer
	writer := csv.NewWriter(&buffer)
	if err := writer.Write(slaExportCSVColumns); err != nil {
		return nil, err
	}
	for _, standing := range report.Tickets {
		row := map[string]string{
			"card_id": standing.CardID, "board_id": standing.BoardID, "requester_principal_id": standing.RequesterPrincipalID,
			"channel": string(standing.Channel), "opened_at": timeOf(&standing.OpenedAt),
			"governed": strconv.FormatBool(standing.Governed), "not_governed_reason": string(standing.NotGovernedReason),
			"policy_revision_id": standing.PolicyRevisionID, "publication_id": standing.PublicationID,
			"started_at": timeOf(standing.StartedAt), "start_evidence": string(standing.StartEvidence), "start_event_id": standing.StartEventID,
			"events_recorded_through": timeOf(standing.EventsRecordedThrough),
		}
		if standing.Governed {
			row["policy_revision"] = strconv.FormatInt(standing.PolicyRevision, 10)
			row["reopen_count"] = strconv.Itoa(standing.ReopenCount)
		}
		if standing.PriorityValue != nil {
			row["priority_value"] = strconv.Itoa(*standing.PriorityValue)
		}
		for prefix, milestone := range map[string]*model.SLAMilestone{"first_response_": standing.FirstResponse, "resolution_": standing.Resolution} {
			if milestone == nil {
				continue
			}
			row[prefix+"state"], row[prefix+"no_target_reason"] = string(milestone.State), string(milestone.NoTargetReason)
			row[prefix+"target_seconds"], row[prefix+"counted_seconds"] = targetOf(milestone.TargetSeconds), secondsOf(milestone.CountedSeconds)
			row[prefix+"due_at"], row[prefix+"reached_at"] = timeOf(milestone.DueAt), timeOf(milestone.ReachedAt)
			row[prefix+"reached_by_event_id"] = milestone.ReachedByEventID
		}
		if resolution := standing.Resolution; resolution != nil {
			row["resolution_cycle"], row["resolution_paused_since"] = strconv.Itoa(resolution.Cycle), timeOf(resolution.PausedSince)
			reasons := make([]string, len(resolution.PauseReasons))
			for index, reason := range resolution.PauseReasons {
				reasons[index] = string(reason)
			}
			row["resolution_pause_reasons"] = strings.Join(reasons, " ")
		}
		earlier := make([]string, len(standing.EarlierResolutionCycles))
		for index, cycle := range standing.EarlierResolutionCycles {
			earlier[index] = string(cycle.State)
		}
		row["earlier_resolution_cycle_states"] = strings.Join(earlier, " ")
		gaps := make([]string, len(standing.EvidenceGaps))
		for index, gap := range standing.EvidenceGaps {
			gaps[index] = string(gap.Kind)
		}
		row["evidence_gaps"] = strings.Join(gaps, " ")
		if operational := standing.Operational; operational != nil {
			row["operational_clock_state"] = string(operational.ClockState)
			row["operational_elapsed_seconds"], row["operational_budget_clock_seconds"] = secondsOf(operational.ElapsedSeconds), secondsOf(operational.BudgetClockSeconds)
			row["operational_waiting_seconds"], row["operational_logged_seconds"] = secondsOf(operational.WaitingSeconds), strconv.FormatInt(operational.LoggedSeconds, 10)
			if operational.BudgetSeconds != nil {
				row["operational_budget_seconds"] = strconv.Itoa(*operational.BudgetSeconds)
			}
			if operational.OverBudget != nil {
				row["operational_over_budget"] = strconv.FormatBool(*operational.OverBudget)
			}
		}
		record := make([]string, len(slaExportCSVColumns))
		for index, column := range slaExportCSVColumns {
			record[index] = row[column]
		}
		if err := writer.Write(record); err != nil {
			return nil, err
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}
