package chatsearch

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge-server/internal/httproutes"
)

// errMessagesOff is the answer to a search before the projects module, which
// records people's messages, is open.
var errMessagesOff = errors.New("the projects module, which holds people's messages, is not open")

// Mount registers the search route on the server's mux.
func (s *Service) Mount(mux httproutes.Mux) {
	mux.HandleFunc("GET /sessions/search", s.handleSearch)
}

// handleSearch serves GET /sessions/search: the caller's chats that match,
// best first, as an array of Hit.
//
//	q               the words to look for; empty lists what the filters leave
//	since, until    RFC 3339 times: chats a person wrote in or started then
//	project         a project's id or name, with everything filed below it
//	repo            a repository's id or name: chats that changed it
//	machine         an instance id, a machine's id or its name
//	harness         claude_code, codex, …
//	every_session   true to search delegates, scheduled jobs and workers too
//	limit           50 when not given, 500 at most
//
// A filter may be given more than once and then holds for any of its values.
func (s *Service) handleSearch(w http.ResponseWriter, r *http.Request) {
	request, err := requestFromQuery(r.URL.Query())
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_search", err.Error())
		return
	}
	request.OwnedByPrincipalID, request.OwnedThroughPeerPrincipalID = requestcaller.SessionScopeFilterOfRequest(r)
	hits, err := s.Search(r.Context(), request)
	var unknown *UnknownPlaceError
	switch {
	case errors.As(err, &unknown):
		httpjson.WriteJSONError(w, http.StatusBadRequest, "unknown_filter_value", unknown.Message)
	case errors.Is(err, errMessagesOff):
		httpjson.WriteJSONError(w, http.StatusServiceUnavailable, "chat_search_off", err.Error())
	case err != nil:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	default:
		httpjson.WriteJSON(w, hits)
	}
}

func requestFromQuery(query url.Values) (Request, error) {
	request := Request{
		Text: query.Get("q"), Projects: query["project"], Repositories: query["repo"],
		Machines: query["machine"], Harnesses: query["harness"],
	}
	for parameter, target := range map[string]*time.Time{"since": &request.Since, "until": &request.Until} {
		if value := query.Get(parameter); value != "" {
			parsed, err := time.Parse(time.RFC3339, value)
			if err != nil {
				return Request{}, fmt.Errorf("%s must be an RFC 3339 time, not %q", parameter, value)
			}
			*target = parsed
		}
	}
	if value := query.Get("every_session"); value != "" {
		every, err := strconv.ParseBool(value)
		if err != nil {
			return Request{}, fmt.Errorf("every_session must be true or false, not %q", value)
		}
		request.EverySession = every
	}
	if value := query.Get("limit"); value != "" {
		limit, err := strconv.Atoi(value)
		if err != nil || limit < 1 {
			return Request{}, fmt.Errorf("limit must be a positive whole number, not %q", value)
		}
		request.Limit = limit
	}
	return request, nil
}
