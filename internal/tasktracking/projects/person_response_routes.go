package projects

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
)

// PersonResponses is the recording of a person's responses and the context
// each chat is given from them.
type PersonResponses struct {
	Recorder   *PersonResponseRecorder
	Summarizer *PersonResponseSummarizer
	// ContextEnabled and ContextMaximumCharacters are read each time a
	// chat's context is asked for.
	ContextEnabled           func() bool
	ContextMaximumCharacters func() int
}

// Pass runs one recording pass, then one summary pass, and answers both.
func (responses *PersonResponses) Pass(ctx context.Context) (PersonResponsesPassReport, error) {
	recorded, err := responses.Recorder.Run(ctx)
	if err != nil {
		return PersonResponsesPassReport{Recorder: recorded}, fmt.Errorf("record a person's responses: %w", err)
	}
	summarized, err := responses.Summarizer.Run(ctx)
	if err != nil {
		return PersonResponsesPassReport{Recorder: recorded, Summarizer: summarized}, fmt.Errorf("summarize the replies a person's responses answered: %w", err)
	}
	return PersonResponsesPassReport{Recorder: recorded, Summarizer: summarized}, nil
}

// PersonResponsesPassReport is what one pass of each did.
type PersonResponsesPassReport struct {
	Recorder   PersonResponseRecorderReport   `json:"recorder"`
	Summarizer PersonResponseSummarizerReport `json:"summarizer"`
}

// ContextForSession is the project context for a chat that runs as
// principalID: empty while projects.context.enabled is off.
func (responses *PersonResponses) ContextForSession(sessionID, principalID string) (ProjectContext, error) {
	if !responses.ContextEnabled() {
		return ProjectContext{Projects: []ProjectContextShare{}}, nil
	}
	return responses.Recorder.Store.ProjectContextForSession(sessionID, principalID, responses.ContextMaximumCharacters())
}

// personResponses is the handlers' PersonResponses, or the reason there is
// none.
func (handlers *Handlers) personResponses() (*PersonResponses, error) {
	if handlers.PersonResponses == nil {
		return nil, fmt.Errorf("%w: this service records no person's responses", ErrInvalid)
	}
	return handlers.PersonResponses, nil
}

// ListPersonResponses is GET /person-responses: the recorded responses,
// newest first, with how many there are of each summary kind and where the
// recorder has read to.
func (handlers *Handlers) ListPersonResponses(writer http.ResponseWriter, request *http.Request) {
	query := request.URL.Query()
	parameters := []string{"session_id", "project_id", "sender_principal_id", "summary_kind", "before_event_id", "limit"}
	for name := range query {
		if !contains(parameters, name) {
			writeError(writer, fmt.Errorf("%w: unknown parameter %q; this route takes session_id, project_id, sender_principal_id, summary_kind, before_event_id and limit", ErrInvalid, name))
			return
		}
	}
	filter := PersonResponseFilter{SessionID: query.Get("session_id"), ProjectID: query.Get("project_id"), SenderPrincipalID: query.Get("sender_principal_id"),
		SummaryKind: query.Get("summary_kind"), Limit: 100, NewestFirst: true}
	for name, target := range map[string]*int64{"before_event_id": &filter.BeforeEventID} {
		if raw := query.Get(name); raw != "" {
			value, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || value < 1 {
				writeError(writer, fmt.Errorf("%w: %s must be a positive whole number", ErrInvalid, name))
				return
			}
			*target = value
		}
	}
	if raw := query.Get("limit"); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > 1000 {
			writeError(writer, fmt.Errorf("%w: limit must be a whole number from 1 to 1000", ErrInvalid))
			return
		}
		filter.Limit = limit
	}
	responses, err := handlers.Store.PersonResponses(filter)
	if err != nil {
		writeError(writer, err)
		return
	}
	counts, err := handlers.Store.PersonResponseCounts()
	if err != nil {
		writeError(writer, err)
		return
	}
	position, err := handlers.Store.PersonResponseReaderPositionNow()
	if err != nil {
		writeError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, personResponsesAnswer{PersonResponses: responses, SummaryKinds: counts, Reader: position})
}

// personResponsesAnswer is GET /person-responses: the responses asked for,
// how many of every response there are by summary kind, and where the
// recorder has read to.
type personResponsesAnswer struct {
	PersonResponses []PersonResponse             `json:"person_responses"`
	SummaryKinds    map[string]int               `json:"summary_kinds"`
	Reader          PersonResponseReaderPosition `json:"reader"`
}

// RunPersonResponses is POST /person-responses/run: one recording pass and
// one summary pass, after moving the recorder back to read_again_from_event_id
// when the body names it. Summaries a model failed are in the report's
// errors; the answer is 502 when any failed.
func (handlers *Handlers) RunPersonResponses(writer http.ResponseWriter, request *http.Request) {
	fields, err := decodeFields(request, "read_again_from_event_id")
	if err != nil {
		writeError(writer, err)
		return
	}
	responses, err := handlers.personResponses()
	if err != nil {
		writeError(writer, err)
		return
	}
	if raw, present := fields["read_again_from_event_id"]; present {
		var eventID int64
		if err := json.Unmarshal(raw, &eventID); err != nil {
			writeError(writer, fmt.Errorf("%w: read_again_from_event_id must be a whole number", ErrInvalid))
			return
		}
		if err := handlers.Store.MovePersonResponseReaderBack(eventID); err != nil {
			writeError(writer, err)
			return
		}
	}
	report, err := responses.Pass(request.Context())
	if err != nil {
		writeError(writer, err)
		return
	}
	status := http.StatusOK
	if len(report.Summarizer.Errors) > 0 {
		status = http.StatusBadGateway
	}
	writeJSON(writer, status, report)
}

// SessionProjectContext is GET /sessions/{session_id}/context: the project
// context the chat is given at its harness's next start, as the person it
// runs as.
func (handlers *Handlers) SessionProjectContext(writer http.ResponseWriter, request *http.Request) {
	responses, err := handlers.personResponses()
	if err != nil {
		writeError(writer, err)
		return
	}
	bridge, err := handlers.Owners.bridge("the session")
	if err != nil {
		writeError(writer, err)
		return
	}
	sessionID := request.PathValue("session_id")
	session, err := bridge.Session(request.Context(), sessionID)
	if err := askOwner("llm-bridge-server, session "+sessionID, err); err != nil {
		writeError(writer, err)
		return
	}
	projectContext, err := responses.ContextForSession(sessionID, session.PrincipalID)
	if err != nil {
		writeError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, sessionProjectContextAnswer{SessionID: sessionID, PrincipalID: session.PrincipalID, Enabled: responses.ContextEnabled(),
		Context: projectContext})
}

// sessionProjectContextAnswer is GET /sessions/{session_id}/context: the
// project context the session's next start is given, the principal it is
// for, and whether projects.context.enabled lets it through.
type sessionProjectContextAnswer struct {
	SessionID   string         `json:"session_id"`
	PrincipalID string         `json:"principal_id"`
	Enabled     bool           `json:"enabled"`
	Context     ProjectContext `json:"context"`
}
