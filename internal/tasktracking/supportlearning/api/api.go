// Package api answers the support learning store's routes, which
// llm-bridge-server mounts at /support-learning/: classification learning
// (datasets frozen from people's labels, candidates, evaluations, promotion,
// replay, stale cards and the reports) and support intelligence (incident
// candidates, next work and people's feedback on both). The store keeps its
// records in its own module (db) and reads what it knows of boards, cards,
// labels, reviews and decisions from issues in Go, through
// issuesapi.SupportLearningReads, never through issues' schema. It holds each
// caller to the board a route names as issues' own routes do, from the same
// grants. The rules are in the package README.
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/httproutes"
	issuesapi "github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/api"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/modeloperations"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/supportlearning/db"
)

// MountPrefix is where the server mounts the store; Handler answers the
// path after it.
const MountPrefix = "/support-learning"

// Switch is a stored server setting that turns a part of the store on.
type Switch struct {
	// Enabled is read at each request, so a change takes effect at once.
	Enabled func() bool
	// SettingName is what an administrator turns on, named in the refusal.
	SettingName string
}

// Switches is the server's switch for each part of the store.
type Switches struct {
	// Learning covers datasets, candidates, evaluations, stale cards and the
	// reports.
	Learning Switch
	// Promotion covers promoting a candidate, and replay. Both need Learning
	// on too.
	Promotion Switch
	// Intelligence covers incident candidates, next work and their feedback.
	Intelligence Switch
}

// answeredOff answers 503 with code, and reports true, while the switch is
// off.
func (s Switch) answeredOff(w http.ResponseWriter, code, off string) bool {
	if s.Enabled() {
		return false
	}
	writeCoded(w, http.StatusServiceUnavailable, code, off+"; an administrator turns on "+s.SettingName)
	return true
}

// API is the store's routes over its own records and issues' reads.
type API struct {
	store  *db.Store
	issues issuesapi.SupportLearningReads
	// modelOperations runs evaluations and replays. Nil when the server runs
	// no operations, and then starting either answers 503.
	modelOperations modeloperations.Operations
	switches        Switches
}

// New builds the API. It panics at boot on a switch with no Enabled or no
// SettingName: a part with no switch could be neither on nor off.
func New(store *db.Store, issues issuesapi.SupportLearningReads, modelOperations modeloperations.Operations, switches Switches) *API {
	for _, part := range []Switch{switches.Learning, switches.Promotion, switches.Intelligence} {
		if part.Enabled == nil || part.SettingName == "" {
			panic("support learning: every switch needs Enabled and SettingName")
		}
	}
	return &API{store: store, issues: issues, modelOperations: modelOperations, switches: switches}
}

// Mount registers every route of the store on the server's mux, each
// answered by serve, which puts the verified caller in the request's context
// (issuesapi.ContextWithCaller), strips every credential header and
// MountPrefix, and hands the request to Handler. The patterns are written out
// because the route classification test reads them from string literals.
func Mount(mux httproutes.Mux, serve http.HandlerFunc) {
	mux.HandleFunc("GET /support-learning/classification-learning-vocabulary", serve)
	mux.HandleFunc("GET /support-learning/support-intelligence-vocabulary", serve)
	mux.HandleFunc("GET /support-learning/boards/{board}/classification/datasets", serve)
	mux.HandleFunc("POST /support-learning/boards/{board}/classification/datasets", serve)
	mux.HandleFunc("GET /support-learning/boards/{board}/classification/candidates", serve)
	mux.HandleFunc("POST /support-learning/boards/{board}/classification/candidates", serve)
	mux.HandleFunc("GET /support-learning/boards/{board}/classification/evaluations", serve)
	mux.HandleFunc("POST /support-learning/boards/{board}/classification/evaluations", serve)
	mux.HandleFunc("GET /support-learning/boards/{board}/classification/promotion", serve)
	mux.HandleFunc("GET /support-learning/boards/{board}/classification/promotion/history", serve)
	mux.HandleFunc("POST /support-learning/boards/{board}/classification/promotion/promote", serve)
	mux.HandleFunc("POST /support-learning/boards/{board}/classification/promotion/withdraw", serve)
	mux.HandleFunc("GET /support-learning/boards/{board}/classification/replays", serve)
	mux.HandleFunc("POST /support-learning/boards/{board}/classification/replays", serve)
	mux.HandleFunc("GET /support-learning/boards/{board}/classification/stale-cards", serve)
	mux.HandleFunc("GET /support-learning/boards/{board}/classification/reports/disagreement", serve)
	mux.HandleFunc("GET /support-learning/boards/{board}/classification/reports/drift", serve)
	mux.HandleFunc("GET /support-learning/boards/{board}/intelligence/incident-candidates", serve)
	mux.HandleFunc("POST /support-learning/boards/{board}/intelligence/incident-candidates/feedback", serve)
	mux.HandleFunc("GET /support-learning/boards/{board}/intelligence/next-work", serve)
	mux.HandleFunc("POST /support-learning/boards/{board}/intelligence/next-work/feedback", serve)
	mux.HandleFunc("GET /support-learning/classification-datasets/{dataset}", serve)
	mux.HandleFunc("GET /support-learning/classification-datasets/{dataset}/revisions", serve)
	mux.HandleFunc("POST /support-learning/classification-datasets/{dataset}/revisions", serve)
	mux.HandleFunc("GET /support-learning/classification-dataset-revisions/{revision}", serve)
	mux.HandleFunc("GET /support-learning/classification-dataset-revisions/{revision}/items", serve)
	mux.HandleFunc("GET /support-learning/classification-candidates/{candidate}", serve)
	mux.HandleFunc("GET /support-learning/classification-evaluations/{evaluation}", serve)
	mux.HandleFunc("GET /support-learning/classification-evaluations/{evaluation}/results", serve)
	mux.HandleFunc("GET /support-learning/classification-replays/{replay}", serve)
}

// Handler answers the store's routes at the path after MountPrefix. Each
// request must carry its caller in its context, as Mount's serve puts it.
func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	handle := func(pattern string, rule accessRule, handler http.HandlerFunc) {
		mux.HandleFunc(pattern, a.gated(rule, handler))
	}
	view, edit, administer := issuesapi.BoardAccessView, issuesapi.BoardAccessEdit, issuesapi.BoardAccessAdminister
	learning := func(handler http.HandlerFunc) http.HandlerFunc {
		return requiring(a.switches.Learning, "classification_learning_off", "classification learning is off on this server", handler)
	}
	promotion := func(handler http.HandlerFunc) http.HandlerFunc {
		return learning(requiring(a.switches.Promotion, "classification_promotion_off", "promoting a classification candidate and replay are off on this server", handler))
	}
	intelligence := func(handler http.HandlerFunc) http.HandlerFunc {
		return requiring(a.switches.Intelligence, "support_intelligence_off", "support intelligence is off on this server", handler)
	}
	onBoardWith := func(part func(http.HandlerFunc) http.HandlerFunc) func(http.HandlerFunc) http.HandlerFunc {
		return func(handler http.HandlerFunc) http.HandlerFunc { return a.requiringBoard(part(handler)) }
	}
	learningOnBoard, promotionOnBoard, intelligenceOnBoard := onBoardWith(learning), onBoardWith(promotion), onBoardWith(intelligence)

	// Vocabularies name no board and hold no card content.
	handle("GET /classification-learning-vocabulary", anyone, a.classificationLearningVocabulary)
	handle("GET /support-intelligence-vocabulary", anyone, a.supportIntelligenceVocabulary)

	// Reading a board's datasets, evaluations and reports needs view on it;
	// freezing data, adding candidates and running evaluations need
	// administer, and so do promotion and replay, which a person makes under
	// their own sign-in.
	handle("GET /boards/{board}/classification/datasets", onBoard(view), learningOnBoard(a.listClassificationDatasets))
	handle("POST /boards/{board}/classification/datasets", onBoard(administer), learningOnBoard(a.createClassificationDataset))
	handle("GET /boards/{board}/classification/candidates", onBoard(view), learningOnBoard(a.listClassificationCandidates))
	handle("POST /boards/{board}/classification/candidates", onBoard(administer), learningOnBoard(a.createClassificationCandidate))
	handle("GET /boards/{board}/classification/evaluations", onBoard(view), learningOnBoard(a.listClassificationEvaluations))
	handle("POST /boards/{board}/classification/evaluations", onBoard(administer), learningOnBoard(a.requiringModelOperations(a.createClassificationEvaluation)))
	handle("GET /boards/{board}/classification/promotion", onBoard(view), learningOnBoard(a.boardClassificationPromotion))
	handle("GET /boards/{board}/classification/promotion/history", onBoard(view), learningOnBoard(a.classificationPromotionHistory))
	handle("POST /boards/{board}/classification/promotion/promote", onBoard(administer), promotionOnBoard(a.promoteClassificationCandidate))
	handle("POST /boards/{board}/classification/promotion/withdraw", onBoard(administer), promotionOnBoard(a.withdrawClassificationPromotion))
	handle("GET /boards/{board}/classification/replays", onBoard(view), learningOnBoard(a.listClassificationReplays))
	handle("POST /boards/{board}/classification/replays", onBoard(administer), promotionOnBoard(a.requiringModelOperations(a.createClassificationReplay)))
	handle("GET /boards/{board}/classification/stale-cards", onBoard(view), learningOnBoard(a.classificationStaleCards))
	handle("GET /boards/{board}/classification/reports/disagreement", onBoard(view), learningOnBoard(a.classificationDisagreementReport))
	handle("GET /boards/{board}/classification/reports/drift", onBoard(view), learningOnBoard(a.classificationDriftReport))

	// Incident candidates read with view; next work and feedback on either
	// are a person's who edits the board.
	handle("GET /boards/{board}/intelligence/incident-candidates", onBoard(view), intelligenceOnBoard(a.incidentCandidates))
	handle("POST /boards/{board}/intelligence/incident-candidates/feedback", onBoard(edit), intelligenceOnBoard(a.incidentGroupFeedback))
	handle("GET /boards/{board}/intelligence/next-work", onBoard(edit), intelligenceOnBoard(a.nextWork))
	handle("POST /boards/{board}/intelligence/next-work/feedback", onBoard(edit), intelligenceOnBoard(a.nextWorkFeedback))

	// A learning record is read by whoever may view its board now, and
	// frozen again by whoever administers it.
	datasetOf := onBoardOfRecord("dataset", "a classification dataset", func(id string) (string, error) {
		dataset, err := a.store.GetClassificationDataset(id)
		if err != nil {
			return "", err
		}
		return dataset.BoardID, nil
	})
	handle("GET /classification-datasets/{dataset}", datasetOf(view), learning(a.classificationDataset))
	handle("GET /classification-datasets/{dataset}/revisions", datasetOf(view), learning(a.listClassificationDatasetRevisions))
	handle("POST /classification-datasets/{dataset}/revisions", datasetOf(administer), learning(a.freezeClassificationDatasetRevision))
	revisionOf := onBoardOfRecord("revision", "a classification dataset revision", func(id string) (string, error) {
		revision, err := a.store.GetClassificationDatasetRevision(id)
		if err != nil {
			return "", err
		}
		return revision.BoardID, nil
	})
	handle("GET /classification-dataset-revisions/{revision}", revisionOf(view), learning(a.classificationDatasetRevision))
	handle("GET /classification-dataset-revisions/{revision}/items", revisionOf(view), learning(a.listClassificationDatasetItems))
	candidateOf := onBoardOfRecord("candidate", "a classification candidate", func(id string) (string, error) {
		candidate, err := a.store.GetClassificationCandidate(id)
		if err != nil {
			return "", err
		}
		return candidate.BoardID, nil
	})
	handle("GET /classification-candidates/{candidate}", candidateOf(view), learning(a.classificationCandidate))
	evaluationOf := onBoardOfRecord("evaluation", "a classification evaluation", func(id string) (string, error) {
		evaluation, err := a.store.GetClassificationEvaluation(id)
		if err != nil {
			return "", err
		}
		return evaluation.BoardID, nil
	})
	handle("GET /classification-evaluations/{evaluation}", evaluationOf(view), learning(a.classificationEvaluation))
	handle("GET /classification-evaluations/{evaluation}/results", evaluationOf(view), learning(a.listClassificationEvaluationResults))
	replayOf := onBoardOfRecord("replay", "a classification replay", func(id string) (string, error) {
		replay, err := a.store.GetClassificationReplay(id)
		if err != nil {
			return "", err
		}
		return replay.BoardID, nil
	})
	handle("GET /classification-replays/{replay}", replayOf(view), learning(a.classificationReplay))
	return mux
}

// accessRule holds a caller whose access is limited to what one route
// needs: nil to go on, or the refusal to answer.
type accessRule func(r *http.Request, access *issuesapi.PrincipalBoardAccess) error

// gated answers a request only for the internal service, an administrator,
// or a principal whose board grants pass rule, read as issues' gate reads
// them. Its refusals are issues' own: 401 for no caller or an unknown one,
// 502 when an owner cannot answer.
func (a *API) gated(rule accessRule, handler http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		caller, _ := issuesapi.CallerFrom(r.Context())
		access, err := a.issues.CallerBoardAccess(caller)
		if err != nil {
			writeRefusal(w, err)
			return
		}
		if access != nil {
			if err := rule(r, access); err != nil {
				writeRefusal(w, err)
				return
			}
		}
		handler(w, r)
	}
}

func anyone(*http.Request, *issuesapi.PrincipalBoardAccess) error { return nil }

// onBoard holds the caller to a level on the board in the path.
func onBoard(needed issuesapi.BoardAccessLevel) accessRule {
	return func(r *http.Request, access *issuesapi.PrincipalBoardAccess) error {
		return access.RequireOnBoard(r.PathValue("board"), needed, r.Method+" "+r.URL.Path)
	}
}

// onBoardOfRecord holds the caller to a level on the board that owns the
// record a path value names. A record that does not exist is unseen: the
// same 404 as one on a board the caller may not view.
func onBoardOfRecord(pathValue, what string, boardOf func(id string) (string, error)) func(issuesapi.BoardAccessLevel) accessRule {
	return func(needed issuesapi.BoardAccessLevel) accessRule {
		return func(r *http.Request, access *issuesapi.PrincipalBoardAccess) error {
			boardID, err := boardOf(r.PathValue(pathValue))
			if err != nil {
				return err
			}
			return access.RequireOnBoard(boardID, needed, what)
		}
	}
}

// requiring answers 503 while part is off.
func requiring(part Switch, code, off string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !part.answeredOff(w, code, off) {
			next(w, r)
		}
	}
}

// requiringBoard answers 404 for a board in the path that does not exist.
func (a *API) requiringBoard(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, err := a.issues.Board(r.PathValue("board")); err != nil {
			writeRefusal(w, err)
			return
		}
		next(w, r)
	}
}

// requiringModelOperations answers 503 when the server gave the API no way
// to run a model.
func (a *API) requiringModelOperations(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.modelOperations == nil {
			writeCoded(w, http.StatusServiceUnavailable, "model_operations_unavailable", "this server runs no model operations for issues")
			return
		}
		next(w, r)
	}
}

// ============================ Requests ============================

// decodedValidJSON reads a request body strictly, since a misspelled field
// must not read as an absent one, and holds it to its own Validate,
// answering 400 itself when either fails.
func decodedValidJSON(w http.ResponseWriter, r *http.Request, into interface{ Validate() error }) bool {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid JSON: %v", err))
		return false
	}
	if err := into.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return false
	}
	return true
}

// revisionFromIfMatch reads If-Match: "<prefix><revision>". A missing header
// is its own answer (428): a write that says nothing about what it saw could
// overwrite anything.
func revisionFromIfMatch(w http.ResponseWriter, r *http.Request, prefix string) (int64, bool) {
	header := r.Header.Get("If-Match")
	if header == "" {
		writeCoded(w, http.StatusPreconditionRequired, "if_match_required",
			fmt.Sprintf(`send If-Match: "%s<revision>", the revision you read; "%s0" for a board that has none`, prefix, prefix))
		return 0, false
	}
	unquoted := strings.TrimSuffix(strings.TrimPrefix(header, `"`), `"`)
	revision, err := strconv.ParseInt(strings.TrimPrefix(unquoted, prefix), 10, 64)
	if !strings.HasPrefix(unquoted, prefix) || err != nil || revision < 0 {
		writeCoded(w, http.StatusBadRequest, "request_invalid", fmt.Sprintf(`If-Match %s is not "%s<revision>"`, header, prefix))
		return 0, false
	}
	return revision, true
}

func entityTag(prefix string, revision int64) string {
	return `"` + prefix + strconv.FormatInt(revision, 10) + `"`
}

// ============================ Answers ============================

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		log.Printf("support learning: writing a %d answer: %v", status, err)
	}
}

// errorAnswer is a refusal's body when it has no code.
type errorAnswer struct {
	Error string `json:"error"`
}

// codedAnswer is a refusal's body with a code a client can branch on.
type codedAnswer struct {
	Code  string `json:"code"`
	Error string `json:"error"`
}

// classificationRefusalAnswer is a refused write's body. Current, when set,
// is the state the caller should have sent against.
type classificationRefusalAnswer struct {
	Code    string `json:"code"`
	Current any    `json:"current,omitempty"`
	Error   string `json:"error"`
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, errorAnswer{Error: message})
}

func writeCoded(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, codedAnswer{Code: code, Error: message})
}

// refusal is an answer a check decided, written as {"error": message}.
type refusal struct {
	status  int
	message string
}

func (r *refusal) Error() string { return fmt.Sprintf("status %d: %s", r.status, r.message) }

// writeRefusal answers err as the routes did while issues served them: a
// refused write with its status and code, a record or board that does not
// exist 404, a cursor the store did not hand out 400, a refusal issues made
// (its gate, its board rules, its person check) as issues writes it, and
// anything else 500.
func writeRefusal(w http.ResponseWriter, err error) {
	var own *refusal
	var classification *db.ClassificationRefusal
	var issues *issuesapi.Refusal
	switch {
	case errors.As(err, &own):
		writeError(w, own.status, own.message)
	case errors.As(err, &classification):
		status := map[db.ClassificationRefusalKind]int{
			db.ClassificationRefusalInvalid:  http.StatusBadRequest,
			db.ClassificationRefusalStale:    http.StatusPreconditionFailed,
			db.ClassificationRefusalConflict: http.StatusConflict,
			db.ClassificationRefusalNotFound: http.StatusNotFound,
		}[classification.Kind]
		writeJSON(w, status, classificationRefusalAnswer{Code: classification.Code, Current: classification.Current, Error: classification.Message})
	case errors.Is(err, db.ErrNotFound), errors.Is(err, issuesapi.ErrNotFound):
		writeError(w, http.StatusNotFound, "not found")
	case errors.Is(err, db.ErrBadCursor):
		writeCoded(w, http.StatusBadRequest, "cursor_invalid", err.Error())
	case errors.As(err, &issues):
		issuesapi.WriteRefusal(w, err)
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}
