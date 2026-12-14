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
	"maps"
	"net/http"
	"slices"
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
// published when the ticket was opened there. Nothing here writes to a card,
// an event, an assignment or a ticket, and nothing here stores a deadline:
// every answer is worked out at the read from the ticket, the card's events,
// the card's priority and the publication that governs it. The README's
// "Contractual SLA" says what each answer means.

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
	// revisions holds each revision read so far, by id.
	revisions map[string]slaRevisionReading
	// ladder and hours are the board's own operational timing, read beside
	// the SLA and never mixed into it.
	ladder *model.PriorityLadder
	hours  *model.BusinessHours
}

// slaRevisionReading is a revision with its calendar compiled.
type slaRevisionReading struct {
	revision *model.SLAPolicyRevision
	calendar *slatiming.Calendar
}

func (a *API) readSLABoard(boardID string) (*slaBoardReading, error) {
	reading := &slaBoardReading{boardID: boardID, revisions: map[string]slaRevisionReading{}}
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

// revision reads a revision and compiles its calendar, once a request.
func (a *API) revision(reading *slaBoardReading, revisionID string) (slaRevisionReading, error) {
	if read, found := reading.revisions[revisionID]; found {
		return read, nil
	}
	revision, err := a.store.GetSLAPolicyRevisionByID(revisionID)
	if err != nil {
		return slaRevisionReading{}, fmt.Errorf("reading %s: %w", revisionID, err)
	}
	calendar, err := slatiming.CompileCalendar(revision.Definition.Calendar)
	if err != nil {
		// A stored definition was valid when it was written, so this is the
		// zone database having lost its zone. No deadline is made up.
		return slaRevisionReading{}, fmt.Errorf("%s cannot be read: %w", revisionID, err)
	}
	reading.revisions[revisionID] = slaRevisionReading{revision, calendar}
	return reading.revisions[revisionID], nil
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
		superseded := model.SupersededByEventID(events)
		for index := range events {
			event := &events[index]
			if len(event.Detail) == 0 || superseded[event.ID] != "" {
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
	governing, err := a.revision(reading, publication.RevisionID)
	if err != nil {
		return standing, err
	}
	revision := governing.revision
	standing.Governed = true
	standing.PolicyRevisionID, standing.PolicyRevision, standing.PublicationID = revision.ID, revision.Revision, publication.ID
	startedAt, startEvidence, startEventID := slaStartOf(ticket, events)
	standing.StartedAt, standing.StartEvidence, standing.StartEventID = &startedAt, startEvidence, startEventID
	standing.PriorityValue = priority

	result := slatiming.Compute(slatiming.Input{
		Definition: revision.Definition, Calendar: governing.calendar, BoardID: ticket.BoardID, Events: events,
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
		Provenance: model.SLAReportProvenance{BoardID: reading.boardID, AsOf: asOf, Window: window, PolicyID: reading.policyID},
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
	report.Provenance.PolicyRevisionIDs = slices.Sorted(maps.Keys(revisionIDs))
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
				a.failSLAExport(exportID, slaExportFailure{model.SLAExportSourceUnavailable, fmt.Sprintf("the export stopped on a fault in this server: %v", recovered)})
			}
		}()
		a.runSLAExport(exportID)
	}()
}

// slaExportFailure is why a job ended without content.
type slaExportFailure struct {
	code   model.SLAExportErrorCode
	detail string
}

func (a *API) failSLAExport(exportID string, failure slaExportFailure) {
	if _, _, err := a.store.FailSLAExport(exportID, failure.code, failure.detail); err != nil {
		log.Printf("[issues-sla] ERROR export %s failed (%s: %s) and that could not be recorded: %v", exportID, failure.code, failure.detail, err)
	}
}

// runSLAExport starts one queued job and collects it. Every way it can end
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
	if failure := a.collectSLAExport(export); failure != nil {
		a.failSLAExport(exportID, *failure)
	}
}

// collectSLAExport stores a started job's content, or says why it could not.
// Who may view the board is asked now, not when the job was accepted: a grant
// taken away in between takes the export with it.
func (a *API) collectSLAExport(export *model.SLAExport) *slaExportFailure {
	if !a.sla.on() {
		return &slaExportFailure{model.SLAExportSwitchedOff, "contractual SLA was switched off on this server before the rows were collected"}
	}
	if _, err := a.store.GetBoard(export.BoardID); err != nil {
		return &slaExportFailure{model.SLAExportSourceUnavailable, fmt.Sprintf("reading board %s: %v", export.BoardID, err)}
	}
	access, administrator, refusal := a.boardAccessOfPrincipal(export.RequestedBy)
	switch {
	case refusal != nil && refusal.Status == http.StatusBadGateway:
		return &slaExportFailure{model.SLAExportAuthorityUnknown, refusal.Message}
	case refusal != nil:
		return &slaExportFailure{model.SLAExportRefusedAuthority, refusal.Message}
	case !administrator && access.LevelOn(export.BoardID) < BoardAccessView:
		return &slaExportFailure{model.SLAExportRefusedAuthority, fmt.Sprintf("%s may not view board %s", export.RequestedBy, export.BoardID)}
	}
	report, err := a.slaReportOfWindow(export.BoardID, export.Window, model.MaximumSLAExportTickets, a.clock().UTC())
	var tooLarge *errSLAWindowTooLarge
	switch {
	case errors.As(err, &tooLarge):
		return &slaExportFailure{model.SLAExportTooManyTickets, err.Error()}
	case err != nil:
		return &slaExportFailure{model.SLAExportSourceUnavailable, err.Error()}
	}
	content, err := slaExportContentOf(export.Format, report)
	if err != nil {
		return &slaExportFailure{model.SLAExportSourceUnavailable, "writing the content: " + err.Error()}
	}
	digest := sha256.Sum256(content)
	if _, _, err := a.store.CompleteSLAExport(export.ID, report.Provenance, len(report.Tickets), content, hex.EncodeToString(digest[:])); err != nil {
		return &slaExportFailure{model.SLAExportSourceUnavailable, "storing the content: " + err.Error()}
	}
	return nil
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

func slaExportContentOf(format model.SLAExportFormat, report *model.SLAReport) ([]byte, error) {
	switch format {
	case model.SLAExportFormatJSON:
		return json.Marshal(report)
	case model.SLAExportFormatCSV:
		return slaReportAsCSV(report)
	}
	return nil, fmt.Errorf("format %q is not one an export is written as", format)
}

// slaCSVColumn is one column of an export written as CSV: its header and how
// one ticket's cell is written. A row is ids, states, times and counts: never
// a card's title or body, a name or an address.
type slaCSVColumn struct {
	header string
	cell   func(model.TicketSLA) string
}

func csvTime(at *time.Time) string {
	if at == nil {
		return ""
	}
	return at.UTC().Format(time.RFC3339Nano)
}

func csvSeconds(seconds float64) string { return strconv.FormatFloat(seconds, 'f', -1, 64) }

func formatInt64(value int64) string { return strconv.FormatInt(value, 10) }

// csvOptional writes a value that may be absent as empty when it is.
func csvOptional[T any](value *T, write func(T) string) string {
	if value == nil {
		return ""
	}
	return write(*value)
}

// csvWords writes a list of words separated by spaces.
func csvWords[T any](values []T, word func(T) string) string {
	words := make([]string, len(values))
	for index, value := range values {
		words[index] = word(value)
	}
	return strings.Join(words, " ")
}

// governedOnly writes a cell only for a governed ticket.
func governedOnly(cell func(model.TicketSLA) string) func(model.TicketSLA) string {
	return func(ticket model.TicketSLA) string {
		if !ticket.Governed {
			return ""
		}
		return cell(ticket)
	}
}

// Each writes one milestone's cell, empty when the ticket has no such
// milestone.
func firstResponseCell(cell func(model.SLAMilestone) string) func(model.TicketSLA) string {
	return func(ticket model.TicketSLA) string { return csvOptional(ticket.FirstResponse, cell) }
}

func resolutionCell(cell func(model.SLAMilestone) string) func(model.TicketSLA) string {
	return func(ticket model.TicketSLA) string { return csvOptional(ticket.Resolution, cell) }
}

func operationalCell(cell func(model.SLAOperationalTiming) string) func(model.TicketSLA) string {
	return func(ticket model.TicketSLA) string { return csvOptional(ticket.Operational, cell) }
}

var (
	milestoneState          = func(m model.SLAMilestone) string { return string(m.State) }
	milestoneNoTargetReason = func(m model.SLAMilestone) string { return string(m.NoTargetReason) }
	milestoneTargetSeconds  = func(m model.SLAMilestone) string { return csvOptional(m.TargetSeconds, formatInt64) }
	milestoneCountedSeconds = func(m model.SLAMilestone) string { return csvSeconds(m.CountedSeconds) }
	milestoneDueAt          = func(m model.SLAMilestone) string { return csvTime(m.DueAt) }
	milestoneReachedAt      = func(m model.SLAMilestone) string { return csvTime(m.ReachedAt) }
	milestoneReachedBy      = func(m model.SLAMilestone) string { return m.ReachedByEventID }
)

// slaExportCSVColumns are the columns of an export written as CSV, in order.
var slaExportCSVColumns = []slaCSVColumn{
	{"card_id", func(t model.TicketSLA) string { return t.CardID }},
	{"board_id", func(t model.TicketSLA) string { return t.BoardID }},
	{"requester_principal_id", func(t model.TicketSLA) string { return t.RequesterPrincipalID }},
	{"channel", func(t model.TicketSLA) string { return string(t.Channel) }},
	{"opened_at", func(t model.TicketSLA) string { return csvTime(&t.OpenedAt) }},
	{"governed", func(t model.TicketSLA) string { return strconv.FormatBool(t.Governed) }},
	{"not_governed_reason", func(t model.TicketSLA) string { return string(t.NotGovernedReason) }},
	{"policy_revision_id", func(t model.TicketSLA) string { return t.PolicyRevisionID }},
	{"policy_revision", governedOnly(func(t model.TicketSLA) string { return formatInt64(t.PolicyRevision) })},
	{"publication_id", func(t model.TicketSLA) string { return t.PublicationID }},
	{"started_at", func(t model.TicketSLA) string { return csvTime(t.StartedAt) }},
	{"start_evidence", func(t model.TicketSLA) string { return string(t.StartEvidence) }},
	{"start_event_id", func(t model.TicketSLA) string { return t.StartEventID }},
	{"priority_value", func(t model.TicketSLA) string { return csvOptional(t.PriorityValue, strconv.Itoa) }},
	{"first_response_state", firstResponseCell(milestoneState)},
	{"first_response_no_target_reason", firstResponseCell(milestoneNoTargetReason)},
	{"first_response_target_seconds", firstResponseCell(milestoneTargetSeconds)},
	{"first_response_counted_seconds", firstResponseCell(milestoneCountedSeconds)},
	{"first_response_due_at", firstResponseCell(milestoneDueAt)},
	{"first_response_reached_at", firstResponseCell(milestoneReachedAt)},
	{"first_response_reached_by_event_id", firstResponseCell(milestoneReachedBy)},
	{"resolution_state", resolutionCell(milestoneState)},
	{"resolution_no_target_reason", resolutionCell(milestoneNoTargetReason)},
	{"resolution_cycle", resolutionCell(func(m model.SLAMilestone) string { return strconv.Itoa(m.Cycle) })},
	{"resolution_target_seconds", resolutionCell(milestoneTargetSeconds)},
	{"resolution_counted_seconds", resolutionCell(milestoneCountedSeconds)},
	{"resolution_due_at", resolutionCell(milestoneDueAt)},
	{"resolution_reached_at", resolutionCell(milestoneReachedAt)},
	{"resolution_reached_by_event_id", resolutionCell(milestoneReachedBy)},
	{"resolution_paused_since", resolutionCell(func(m model.SLAMilestone) string { return csvTime(m.PausedSince) })},
	{"resolution_pause_reasons", resolutionCell(func(m model.SLAMilestone) string {
		return csvWords(m.PauseReasons, func(reason model.SLAPauseReason) string { return string(reason) })
	})},
	{"reopen_count", governedOnly(func(t model.TicketSLA) string { return strconv.Itoa(t.ReopenCount) })},
	{"earlier_resolution_cycle_states", func(t model.TicketSLA) string { return csvWords(t.EarlierResolutionCycles, milestoneState) }},
	{"evidence_gaps", func(t model.TicketSLA) string {
		return csvWords(t.EvidenceGaps, func(gap model.SLAEvidenceGap) string { return string(gap.Kind) })
	}},
	{"events_recorded_through", func(t model.TicketSLA) string { return csvTime(t.EventsRecordedThrough) }},
	{"operational_clock_state", operationalCell(func(o model.SLAOperationalTiming) string { return string(o.ClockState) })},
	{"operational_elapsed_seconds", operationalCell(func(o model.SLAOperationalTiming) string { return csvSeconds(o.ElapsedSeconds) })},
	{"operational_budget_clock_seconds", operationalCell(func(o model.SLAOperationalTiming) string { return csvSeconds(o.BudgetClockSeconds) })},
	{"operational_waiting_seconds", operationalCell(func(o model.SLAOperationalTiming) string { return csvSeconds(o.WaitingSeconds) })},
	{"operational_logged_seconds", operationalCell(func(o model.SLAOperationalTiming) string { return formatInt64(o.LoggedSeconds) })},
	{"operational_budget_seconds", operationalCell(func(o model.SLAOperationalTiming) string { return csvOptional(o.BudgetSeconds, strconv.Itoa) })},
	{"operational_over_budget", operationalCell(func(o model.SLAOperationalTiming) string { return csvOptional(o.OverBudget, strconv.FormatBool) })},
}

func slaReportAsCSV(report *model.SLAReport) ([]byte, error) {
	var buffer bytes.Buffer
	writer := csv.NewWriter(&buffer)
	record := make([]string, len(slaExportCSVColumns))
	for index, column := range slaExportCSVColumns {
		record[index] = column.header
	}
	if err := writer.Write(record); err != nil {
		return nil, err
	}
	for _, ticket := range report.Tickets {
		for index, column := range slaExportCSVColumns {
			record[index] = column.cell(ticket)
		}
		if err := writer.Write(record); err != nil {
			return nil, err
		}
	}
	writer.Flush()
	return buffer.Bytes(), writer.Error()
}
