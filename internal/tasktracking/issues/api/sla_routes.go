package api

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/boundedtext"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/db"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/slatiming"
)

// The contractual SLA routes. routes.go registers them, and the README's
// "Contractual SLA routes" says what each answers.

const slaPublicationEntityTagPrefix = "sla-publication-"

func (a *API) slaVocabulary(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, model.TheSLAVocabulary())
}

// boardSLA answers with the switch off too: that is how a client learns it
// is off.
func (a *API) boardSLA(w http.ResponseWriter, r *http.Request) {
	a.writeBoardSLA(w, r.PathValue("board"))
}

// writeBoardSLA answers the board's policy, with the sequence a publish or a
// withdrawal must name as its ETag.
func (a *API) writeBoardSLA(w http.ResponseWriter, boardID string) {
	policy, err := a.store.SLAPolicyOfBoard(boardID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	sla := model.BoardSLA{BoardID: boardID, Enabled: a.sla.on(), Policy: policy}
	var sequence int64
	if policy != nil {
		sla.GovernsNewTickets = sla.Enabled && policy.PublishedRevision != nil
		sequence = policy.PublicationSequence
	}
	w.Header().Set("ETag", entityTag(slaPublicationEntityTagPrefix, sequence))
	writeJSON(w, http.StatusOK, sla)
}

func (a *API) listSLARevisions(w http.ResponseWriter, r *http.Request) {
	revisions, err := a.store.ListSLAPolicyRevisions(r.PathValue("board"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, revisions)
}

func (a *API) createSLARevision(w http.ResponseWriter, r *http.Request) {
	var request model.CreateSLAPolicyRevisionRequest
	if !decodedValidJSON(w, r, &request) {
		return
	}
	revision, err := a.store.CreateSLAPolicyRevision(r.PathValue("board"), request.Definition, request.Note, routingActor(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, revision)
}

func (a *API) boardSLARevisionByNumber(w http.ResponseWriter, r *http.Request) {
	number, err := strconv.ParseInt(r.PathValue("number"), 10, 64)
	if err != nil || number < 1 {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	revision, err := a.store.GetSLAPolicyRevision(r.PathValue("board"), number)
	if err != nil {
		mapDBErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, revision)
}

func (a *API) publishBoardSLA(w http.ResponseWriter, r *http.Request) {
	a.changeSLAPublication(w, r, &model.PublishSLAPolicyRequest{})
}

func (a *API) withdrawBoardSLA(w http.ResponseWriter, r *http.Request) {
	a.changeSLAPublication(w, r, &model.WithdrawSLAPolicyRequest{})
}

// changeSLAPublication publishes a revision or withdraws the policy. It is a
// person's own decision: a publication is a promise made to everyone who
// writes in from then on, and it carries that person's id for good.
func (a *API) changeSLAPublication(w http.ResponseWriter, r *http.Request, change model.SLAPublicationChange) {
	boardID := r.PathValue("board")
	personID := a.personActingUnderTheirOwnSignIn(w, r, "a board's SLA policy is published or withdrawn by a person, under their own sign-in")
	if personID == "" {
		return
	}
	expectedSequence, ok := revisionFromIfMatch(w, r, slaPublicationEntityTagPrefix)
	if !ok || !decodedValidJSON(w, r, change) {
		return
	}
	err := a.store.ChangeSLAPublication(boardID, change, expectedSequence, personID)
	switch {
	case errors.Is(err, db.ErrSLAPublicationChanged):
		writeError(w, http.StatusPreconditionFailed, err.Error())
	case errors.Is(err, db.ErrSLAPolicyNotPublished):
		writeCoded(w, http.StatusConflict, "sla_not_published", err.Error())
	case errors.Is(err, db.ErrSLARevisionAlreadyInForce):
		writeCoded(w, http.StatusConflict, "sla_revision_already_in_force", err.Error())
	case errors.Is(err, db.ErrNotFound):
		writeError(w, http.StatusNotFound, "this board has no such SLA policy revision")
	case err != nil:
		writeError(w, http.StatusInternalServerError, err.Error())
	default:
		a.writeBoardSLA(w, boardID)
	}
}

// boardSLAPublications answers the policy's history, newest first.
func (a *API) boardSLAPublications(w http.ResponseWriter, r *http.Request) {
	publications, err := a.store.SLAPublicationsOfBoard(r.PathValue("board"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	slices.Reverse(publications)
	writeJSON(w, http.StatusOK, publications)
}

func (a *API) previewBoardSLA(w http.ResponseWriter, r *http.Request) {
	boardID := r.PathValue("board")
	var request model.PreviewSLARequest
	if !decodedValidJSON(w, r, &request) {
		return
	}
	definition := request.Definition
	if definition == nil {
		revision, err := a.store.GetSLAPolicyRevision(boardID, request.Revision)
		if err != nil {
			mapDBErr(w, err)
			return
		}
		definition = &revision.Definition
	}
	calendar, err := slatiming.CompileCalendar(definition.Calendar)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// A target the calendar never counts has no deadline, and none is shown.
	dueAt := func(seconds *int64) *time.Time {
		if seconds == nil {
			return nil
		}
		deadline, found := calendar.AddWorkingSeconds(request.StartsAt, float64(*seconds))
		if !found {
			return nil
		}
		deadline = deadline.UTC()
		return &deadline
	}
	preview := model.SLAPreview{BoardID: boardID, StartsAt: request.StartsAt.UTC(), TZID: definition.Calendar.TZID, Targets: []model.SLAPreviewTarget{}}
	for _, target := range definition.Targets {
		preview.Targets = append(preview.Targets, model.SLAPreviewTarget{
			PriorityValue:        target.PriorityValue,
			FirstResponseSeconds: target.FirstResponseSeconds, FirstResponseDueAt: dueAt(target.FirstResponseSeconds),
			ResolutionSeconds: target.ResolutionSeconds, ResolutionDueAt: dueAt(target.ResolutionSeconds),
		})
	}
	writeJSON(w, http.StatusOK, preview)
}

// slaReportWindow reads ?opened_from= and ?opened_to=. A report that names
// no window is of the tickets opened in the last thirty days, up to asOf.
func slaReportWindow(r *http.Request, asOf time.Time) (model.SLAWindow, error) {
	window := model.SLAWindow{To: asOf}
	for _, parameter := range []struct {
		name string
		into *time.Time
	}{{"opened_from", &window.From}, {"opened_to", &window.To}} {
		raw := r.URL.Query().Get(parameter.name)
		if raw == "" {
			continue
		}
		at, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return window, fmt.Errorf("%s must be an RFC 3339 time, got %q", parameter.name, boundedtext.Value(raw))
		}
		*parameter.into = at.UTC()
	}
	if window.From.IsZero() {
		window.From = window.To.Add(-model.DefaultSLAReportWindowDays * 24 * time.Hour)
	}
	return window, model.ValidateSLAWindow(window.From, window.To)
}

func (a *API) boardSLAReport(w http.ResponseWriter, r *http.Request) {
	boardID := r.PathValue("board")
	asOf := a.clock().UTC()
	window, err := slaReportWindow(r, asOf)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	limit, ok := pageLimit(w, r)
	if !ok {
		return
	}
	offset, err := optionalNonNegativeIntegerParameter(r, "offset")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	report, err := a.slaReportOfWindow(boardID, window, model.MaximumSLAReportTickets, asOf)
	var tooLarge *errSLAWindowTooLarge
	if errors.As(err, &tooLarge) {
		writeCoded(w, http.StatusUnprocessableEntity, "sla_report_too_large",
			err.Error()+fmt.Sprintf(", or ask for an export (POST /boards/%s/sla/exports), which takes up to %d", boardID, model.MaximumSLAExportTickets))
		return
	}
	if err != nil {
		writeSLAReadError(w, err)
		return
	}
	// The totals are of the whole window; the rows are one page of it.
	every := report.Tickets
	start, end := min(offset, len(every)), min(offset+limit, len(every))
	report.Tickets = every[start:end]
	if end < len(every) {
		report.NextOffset = &end
	}
	writeJSON(w, http.StatusOK, report)
}

// listSLAExports answers a person the exports they asked for and nobody
// else's. The internal service and an administrator, whom nothing narrows,
// see the board's.
func (a *API) listSLAExports(w http.ResponseWriter, r *http.Request) {
	limit, ok := pageLimit(w, r)
	if !ok {
		return
	}
	requestedBy := ""
	if access := principalBoardAccessFrom(r); access != nil {
		requestedBy = access.PrincipalID
	}
	exports, err := a.store.ListSLAExportsOfBoard(r.PathValue("board"), requestedBy, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for index := range exports {
		asRead, err := a.slaExportAsRead(&exports[index])
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		exports[index] = *asRead
	}
	writeJSON(w, http.StatusOK, exports)
}

// createSLAExport accepts a job and starts it. An export is collected under
// one person's authority and handed back to that person, so somebody has to
// be asking.
func (a *API) createSLAExport(w http.ResponseWriter, r *http.Request) {
	requestedBy := callerPrincipalID(r)
	if requestedBy == "" {
		writeCoded(w, http.StatusForbidden, "principal_required",
			"an export is collected under the authority of the principal who asks for it, and handed only to them; the internal service names nobody")
		return
	}
	var request model.CreateSLAExportRequest
	if !decodedValidJSON(w, r, &request) {
		return
	}
	export, err := a.store.CreateSLAExport(r.PathValue("board"), requestedBy, model.SLAWindow{From: request.OpenedFrom, To: request.OpenedTo}, request.Format)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	a.startSLAExport(export.ID)
	w.Header().Set("Location", "/sla-exports/"+export.ID)
	writeJSON(w, http.StatusAccepted, export)
}

// slaExportForCaller reads the route's job for the request's caller. The
// gate has already held the caller to viewing the job's board, as that stands
// now; this holds a person to their own jobs. Another person's job is the
// same 404 as one that does not exist.
func (a *API) slaExportForCaller(r *http.Request) (*model.SLAExport, error) {
	export, err := a.store.GetSLAExport(r.PathValue("export"))
	if err != nil {
		return nil, dbRefusal(err)
	}
	if access := principalBoardAccessFrom(r); access != nil && access.PrincipalID != export.RequestedBy {
		return nil, &Refusal{Status: http.StatusNotFound, Message: "not found"}
	}
	return a.slaExportAsRead(export)
}

func (a *API) slaExport(w http.ResponseWriter, r *http.Request) {
	export, err := a.slaExportForCaller(r)
	if err != nil {
		writeRefusal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, export)
}

func (a *API) slaExportContent(w http.ResponseWriter, r *http.Request) {
	export, err := a.slaExportForCaller(r)
	if err != nil {
		writeRefusal(w, err)
		return
	}
	if export.State != model.SLAExportCompleted {
		writeCoded(w, http.StatusConflict, "sla_export_not_completed",
			fmt.Sprintf("%s is %s and has no content; read GET /sla-exports/%s for how it went", export.ID, export.State, export.ID))
		return
	}
	content, err := a.store.SLAExportContent(export.ID)
	if err != nil {
		mapDBErr(w, err)
		return
	}
	contentType := "application/json"
	if export.Format == model.SLAExportFormatCSV {
		contentType = "text/csv; charset=utf-8"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.%s"`, export.ID, export.Format))
	w.Header().Set("ETag", `"sha256-`+export.ContentSHA256+`"`)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(content); err != nil {
		log.Printf("[issues-sla] export %s: writing its content to the reader: %v", export.ID, err)
	}
}

// cardSLA answers how the card's ticket stands on each board it sits on
// that the caller may view. A card that is no ticket, or sits on no such
// board, is 404: there is nothing an SLA could be about.
func (a *API) cardSLA(w http.ResponseWriter, r *http.Request) {
	cardID := r.PathValue("card")
	tickets, err := a.store.SLATicketPlacementsOfCard(cardID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	onlyBoardID := r.URL.Query().Get("board_id")
	access := principalBoardAccessFrom(r)
	answer := model.CardSLA{CardID: cardID, AsOf: a.clock().UTC(), Boards: []model.TicketSLA{}}
	for _, ticket := range tickets {
		if (onlyBoardID != "" && ticket.BoardID != onlyBoardID) || (access != nil && access.LevelOn(ticket.BoardID) < BoardAccessView) {
			continue
		}
		reading, err := a.readSLABoard(ticket.BoardID)
		if err != nil {
			writeSLAReadError(w, err)
			return
		}
		standings, err := a.ticketSLAsOf(reading, []db.SLATicketOnBoard{ticket}, answer.AsOf)
		if err != nil {
			writeSLAReadError(w, err)
			return
		}
		answer.Boards = append(answer.Boards, standings...)
	}
	if len(answer.Boards) == 0 {
		writeCoded(w, http.StatusNotFound, "not_a_ticket_on_a_board", "this card is not a ticket on a board you may view, so it has no SLA to report")
		return
	}
	writeJSON(w, http.StatusOK, answer)
}
