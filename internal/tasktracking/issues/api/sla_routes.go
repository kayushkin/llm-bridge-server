package api

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/boundedtext"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/db"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/slatiming"
)

// ============================ Contractual SLA ============================
//
//	/sla-vocabulary                      — GET
//	/boards/:id/sla                      — GET  the policy and whether it governs new tickets
//	/boards/:id/sla/revisions            — GET | POST a new revision (publishes nothing)
//	/boards/:id/sla/revisions/:number    — GET
//	/boards/:id/sla/publish              — POST (a person; If-Match: "sla-publication-<sequence>")
//	/boards/:id/sla/withdraw             — POST (a person; the same If-Match)
//	/boards/:id/sla/publications         — GET  every publication and withdrawal, newest first
//	/boards/:id/sla/preview              — POST what a definition would promise; stores nothing
//	/boards/:id/sla/report               — GET  ?opened_from=&opened_to=&limit=&offset=
//	/boards/:id/sla/exports              — GET | POST ask for an export of a window
//	/sla-exports/:id                     — GET  the job, to the person who asked
//	/sla-exports/:id/content             — GET  its content, to the person who asked
//	/cards/:id/sla?board_id=             — GET  how the ticket stands on each board

const slaPublicationEntityTagPrefix = "sla-publication-"

func (a *API) slaVocabulary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, model.TheSLAVocabulary())
}

func (a *API) boardSLARoutes(w http.ResponseWriter, r *http.Request, boardID string, rest []string) {
	if _, err := a.store.GetBoard(boardID); err != nil {
		mapDBErr(w, err)
		return
	}
	// What the board's SLA is can be read with the switch off: it is how a
	// client learns that it is off.
	if len(rest) == 0 {
		a.boardSLA(w, r, boardID)
		return
	}
	if !a.requireSLA(w) {
		return
	}
	switch {
	case len(rest) == 1 && rest[0] == "revisions":
		a.boardSLARevisions(w, r, boardID)
	case len(rest) == 2 && rest[0] == "revisions":
		a.boardSLARevisionByNumber(w, r, boardID, rest[1])
	case len(rest) == 1 && rest[0] == "publish":
		a.publishBoardSLA(w, r, boardID, true)
	case len(rest) == 1 && rest[0] == "withdraw":
		a.publishBoardSLA(w, r, boardID, false)
	case len(rest) == 1 && rest[0] == "publications":
		a.boardSLAPublications(w, r, boardID)
	case len(rest) == 1 && rest[0] == "preview":
		a.previewBoardSLA(w, r, boardID)
	case len(rest) == 1 && rest[0] == "report":
		a.boardSLAReport(w, r, boardID)
	case len(rest) == 1 && rest[0] == "exports":
		a.boardSLAExports(w, r, boardID)
	default:
		writeError(w, http.StatusNotFound, "not found")
	}
}

func (a *API) boardSLANow(boardID string) (*model.BoardSLA, error) {
	policy, err := a.store.SLAPolicyOfBoard(boardID)
	if err != nil {
		return nil, err
	}
	enabled := a.slaEnabled()
	return &model.BoardSLA{
		BoardID: boardID, Enabled: enabled, Policy: policy,
		GovernsNewTickets: enabled && policy != nil && policy.PublishedRevision != nil,
	}, nil
}

func publicationSequenceOf(sla *model.BoardSLA) int64 {
	if sla.Policy == nil {
		return 0
	}
	return sla.Policy.PublicationSequence
}

func (a *API) writeBoardSLA(w http.ResponseWriter, boardID string) {
	sla, err := a.boardSLANow(boardID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("ETag", entityTag(slaPublicationEntityTagPrefix, publicationSequenceOf(sla)))
	writeJSON(w, http.StatusOK, sla)
}

func (a *API) boardSLA(w http.ResponseWriter, r *http.Request, boardID string) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	a.writeBoardSLA(w, boardID)
}

func slaNoteRefusal(note string) string {
	if len(note) > model.MaximumSLANoteLength {
		return fmt.Sprintf("note is %d bytes; at most %d", len(note), model.MaximumSLANoteLength)
	}
	return ""
}

func (a *API) boardSLARevisions(w http.ResponseWriter, r *http.Request, boardID string) {
	switch r.Method {
	case http.MethodGet:
		revisions, err := a.store.ListSLAPolicyRevisions(boardID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, revisions)
	case http.MethodPost:
		var request model.CreateSLAPolicyRevisionRequest
		if !decodedStrictJSON(w, r, &request) {
			return
		}
		if err := request.Definition.Validate(); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if refusal := slaNoteRefusal(request.Note); refusal != "" {
			writeError(w, http.StatusBadRequest, refusal)
			return
		}
		revision, err := a.store.CreateSLAPolicyRevision(boardID, request.Definition, request.Note, routingActor(r))
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, revision)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (a *API) boardSLARevisionByNumber(w http.ResponseWriter, r *http.Request, boardID, number string) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	revisionNumber, err := strconv.ParseInt(number, 10, 64)
	if err != nil || revisionNumber < 1 {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	revision, err := a.store.GetSLAPolicyRevision(boardID, revisionNumber)
	if err != nil {
		mapDBErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, revision)
}

// publishBoardSLA puts one revision in force, or withdraws the policy. It is
// a person's own decision: a publication is a promise made to everyone who
// writes in from then on, and it carries that person's id for good.
func (a *API) publishBoardSLA(w http.ResponseWriter, r *http.Request, boardID string, publish bool) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	personID := a.personActingUnderTheirOwnSignIn(w, r, "a board's SLA policy is published or withdrawn by a person, under their own sign-in")
	if personID == "" {
		return
	}
	expectedSequence, ok := revisionFromIfMatch(w, r, slaPublicationEntityTagPrefix)
	if !ok {
		return
	}
	var revisionNumber int64
	var note string
	if publish {
		var request model.PublishSLAPolicyRequest
		if !decodedStrictJSON(w, r, &request) {
			return
		}
		if request.Revision < 1 {
			writeError(w, http.StatusBadRequest, "revision is required: the number of the revision to publish")
			return
		}
		revisionNumber, note = request.Revision, request.Note
	} else {
		var request model.WithdrawSLAPolicyRequest
		if !decodedStrictJSON(w, r, &request) {
			return
		}
		note = request.Note
	}
	if refusal := slaNoteRefusal(note); refusal != "" {
		writeError(w, http.StatusBadRequest, refusal)
		return
	}
	_, err := a.store.PublishSLAPolicy(boardID, revisionNumber, expectedSequence, personID, note)
	switch {
	case errors.Is(err, db.ErrSLAPublicationChanged):
		writeError(w, http.StatusPreconditionFailed, err.Error())
		return
	case errors.Is(err, db.ErrSLAPolicyNotPublished):
		writeCoded(w, http.StatusConflict, "sla_not_published", err.Error())
		return
	case errors.Is(err, db.ErrSLARevisionAlreadyInForce):
		writeCoded(w, http.StatusConflict, "sla_revision_already_in_force", err.Error())
		return
	case errors.Is(err, db.ErrNotFound):
		writeError(w, http.StatusNotFound, "this board has no such SLA policy revision")
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	a.writeBoardSLA(w, boardID)
}

func (a *API) boardSLAPublications(w http.ResponseWriter, r *http.Request, boardID string) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	publications, err := a.store.SLAPublicationsOfBoard(boardID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	newestFirst := make([]model.SLAPolicyPublication, len(publications))
	for index, publication := range publications {
		newestFirst[len(publications)-1-index] = publication
	}
	writeJSON(w, http.StatusOK, newestFirst)
}

func (a *API) previewBoardSLA(w http.ResponseWriter, r *http.Request, boardID string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var request model.PreviewSLARequest
	if !decodedStrictJSON(w, r, &request) {
		return
	}
	if (request.Revision > 0) == (request.Definition != nil) || request.Revision < 0 {
		writeError(w, http.StatusBadRequest, "give exactly one of revision (a stored revision's number) and definition (one not stored)")
		return
	}
	if request.StartsAt.IsZero() {
		writeError(w, http.StatusBadRequest, "starts_at is required: the RFC 3339 time the ticket's clock would start")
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
	} else if err := definition.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	calendar, err := slatiming.CompileCalendar(definition.Calendar)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	preview := model.SLAPreview{BoardID: boardID, StartsAt: request.StartsAt.UTC(), TZID: definition.Calendar.TZID, Targets: []model.SLAPreviewTarget{}}
	dueAt := func(seconds *int64) *time.Time {
		if seconds == nil {
			return nil
		}
		// A target the calendar never counts has no deadline, and none is
		// shown.
		deadline, found := calendar.AddWorkingSeconds(request.StartsAt, float64(*seconds))
		if !found {
			return nil
		}
		deadline = deadline.UTC()
		return &deadline
	}
	for _, target := range definition.Targets {
		preview.Targets = append(preview.Targets, model.SLAPreviewTarget{
			PriorityValue:        target.PriorityValue,
			FirstResponseSeconds: target.FirstResponseSeconds, FirstResponseDueAt: dueAt(target.FirstResponseSeconds),
			ResolutionSeconds: target.ResolutionSeconds, ResolutionDueAt: dueAt(target.ResolutionSeconds),
		})
	}
	writeJSON(w, http.StatusOK, preview)
}

// ============================ Report ============================

func optionalTimeParameter(r *http.Request, name string) (time.Time, error) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return time.Time{}, nil
	}
	at, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("%s must be an RFC 3339 time, got %q", name, boundedtext.Value(raw))
	}
	return at.UTC(), nil
}

func (a *API) boardSLAReport(w http.ResponseWriter, r *http.Request, boardID string) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	asOf := a.clock().UTC()
	from, err := optionalTimeParameter(r, "opened_from")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	to, err := optionalTimeParameter(r, "opened_to")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// A report that names no window is of the tickets opened in the last
	// thirty days, up to now.
	if to.IsZero() {
		to = asOf
	}
	if from.IsZero() {
		from = to.Add(-model.DefaultSLAReportWindowDays * 24 * time.Hour)
	}
	if err := model.ValidateSLAWindow(from, to); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	limit, err := optionalNonNegativeIntegerParameter(r, "limit")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	switch {
	case limit == 0:
		limit = model.DefaultSLAReportPageLimit
	case limit > model.MaximumSLAReportPageLimit:
		writeError(w, http.StatusBadRequest, fmt.Sprintf("limit is at most %d, got %d", model.MaximumSLAReportPageLimit, limit))
		return
	}
	offset, err := optionalNonNegativeIntegerParameter(r, "offset")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	report, err := a.slaReportOfWindow(boardID, model.SLAWindow{From: from, To: to}, model.MaximumSLAReportTickets, asOf)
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
	report.Tickets = []model.TicketSLA{}
	if offset < len(every) {
		end := min(offset+limit, len(every))
		report.Tickets = every[offset:end]
		if end < len(every) {
			report.NextOffset = &end
		}
	}
	writeJSON(w, http.StatusOK, report)
}

// ============================ Exports ============================

// The default and the most export jobs one list answers.
const (
	defaultSLAExportListLimit = 50
	maximumSLAExportListLimit = 200
)

func (a *API) boardSLAExports(w http.ResponseWriter, r *http.Request, boardID string) {
	switch r.Method {
	case http.MethodGet:
		limit, err := optionalNonNegativeIntegerParameter(r, "limit")
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		switch {
		case limit == 0:
			limit = defaultSLAExportListLimit
		case limit > maximumSLAExportListLimit:
			writeError(w, http.StatusBadRequest, fmt.Sprintf("limit is at most %d, got %d", maximumSLAExportListLimit, limit))
			return
		}
		// A person sees the exports they asked for and nobody else's. The
		// internal service and an administrator, whom nothing narrows, see
		// the board's.
		requestedBy := ""
		if access := principalBoardAccessFrom(r); access != nil {
			requestedBy = access.PrincipalID
		}
		exports, err := a.store.ListSLAExportsOfBoard(boardID, requestedBy, limit)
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
	case http.MethodPost:
		// An export is collected under one person's authority and handed
		// back to that person, so somebody has to be asking.
		requestedBy := callerPrincipalID(r)
		if requestedBy == "" {
			writeCoded(w, http.StatusForbidden, "principal_required",
				"an export is collected under the authority of the principal who asks for it, and handed only to them; the internal service names nobody")
			return
		}
		var request model.CreateSLAExportRequest
		if !decodedStrictJSON(w, r, &request) {
			return
		}
		if err := request.Validate(); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		export, err := a.store.CreateSLAExport(boardID, requestedBy, model.SLAWindow{From: request.OpenedFrom, To: request.OpenedTo}, request.Format)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		a.startSLAExport(export.ID)
		w.Header().Set("Location", "/sla-exports/"+export.ID)
		writeJSON(w, http.StatusAccepted, export)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// slaExportForCaller reads a job for the request's caller. The gate has
// already held the caller to viewing the job's board, as that stands now;
// this holds a person to their own jobs. Another person's job is the same
// 404 as one that does not exist.
func (a *API) slaExportForCaller(w http.ResponseWriter, r *http.Request, exportID string) *model.SLAExport {
	export, err := a.store.GetSLAExport(exportID)
	if err != nil {
		mapDBErr(w, err)
		return nil
	}
	if access := principalBoardAccessFrom(r); access != nil && access.PrincipalID != export.RequestedBy {
		writeError(w, http.StatusNotFound, "not found")
		return nil
	}
	export, err = a.slaExportAsRead(export)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return nil
	}
	return export
}

func (a *API) slaExportRoutes(w http.ResponseWriter, r *http.Request) {
	parts := splitPathAfter(r.URL.Path, "/sla-exports/")
	if parts[0] == "" || len(parts) > 2 || (len(parts) == 2 && parts[1] != "content") {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !a.requireSLA(w) {
		return
	}
	export := a.slaExportForCaller(w, r, parts[0])
	if export == nil {
		return
	}
	if len(parts) == 1 {
		writeJSON(w, http.StatusOK, export)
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
	w.Write(content)
}

// ============================ One card ============================

// cardSLA answers how the card's ticket stands on each board it sits on
// that the caller may view. A card that is no ticket, or sits on no such
// board, is 404: there is nothing an SLA could be about.
func (a *API) cardSLA(w http.ResponseWriter, r *http.Request, cardID string) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !a.requireSLA(w) {
		return
	}
	tickets, err := a.store.SLATicketPlacementsOfCard(cardID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	onlyBoardID := r.URL.Query().Get("board_id")
	access := principalBoardAccessFrom(r)
	asOf := a.clock().UTC()
	answer := model.CardSLA{CardID: cardID, AsOf: asOf, Boards: []model.TicketSLA{}}
	for _, ticket := range tickets {
		if onlyBoardID != "" && ticket.BoardID != onlyBoardID {
			continue
		}
		if access != nil && access.LevelOn(ticket.BoardID) < BoardAccessView {
			continue
		}
		reading, err := a.readSLABoard(ticket.BoardID)
		if err != nil {
			writeSLAReadError(w, err)
			return
		}
		standings, err := a.ticketSLAsOf(reading, []db.SLATicketOnBoard{ticket}, asOf)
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
