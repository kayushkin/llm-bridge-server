package projects

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/kayushkin/llm-bridge-server/postgresstorage"
)

// A session filing is what the session filer (session_filer.go) concluded
// about one chat session: the project it filed the session under, marked
// unsure when the odds were low, that no project covers it, or that there was
// nothing to file; and the kind of chat it was. Every judgment is a row, so a
// link the filer made can be traced to the evidence, the model and the odds
// behind it, and so a session is judged again only when there is reason to.

// Statuses of a session filing.
const (
	// SessionFilingFiled: the filer filed the session; Unsure says it was a
	// guess.
	SessionFilingFiled = "filed"
	// SessionFilingProposed: no project covers the session; a person decides.
	SessionFilingProposed = "proposed"
	// SessionFilingAccepted: a person confirmed the filing, or chose the
	// project themselves through it.
	SessionFilingAccepted = "accepted"
	// SessionFilingDismissed: a person said to leave the session unfiled.
	SessionFilingDismissed = "dismissed"
	// SessionFilingSuperseded: a later judgment, or someone filing the
	// session directly, replaced the proposal before anyone decided on it.
	SessionFilingSuperseded = "superseded"
	// SessionFilingNothingToFile: the chat has no aim: a test message, a
	// bare greeting, or a chat no person wrote in.
	SessionFilingNothingToFile = "nothing_to_file"
	// SessionFilingLeftAsFiled: someone else had filed the session, so the
	// filer recorded its own pick and the chat's kind and left the link alone.
	SessionFilingLeftAsFiled = "left_as_filed"
)

// SessionFilingStatuses lists every status.
var SessionFilingStatuses = []string{SessionFilingFiled, SessionFilingProposed, SessionFilingAccepted, SessionFilingDismissed,
	SessionFilingSuperseded, SessionFilingNothingToFile, SessionFilingLeftAsFiled}

// What the filer read about the session.
const (
	// SessionFilingEvidenceMessages: what the person wrote in the chat.
	SessionFilingEvidenceMessages = "messages"
	// SessionFilingEvidenceMessagesAndBrief: what the person wrote, and
	// llm-bridge-server's brief of the chat.
	SessionFilingEvidenceMessagesAndBrief = "messages_and_brief"
	// SessionFilingEvidenceBrief: the brief alone, for a chat with no message
	// recorded as a person's.
	SessionFilingEvidenceBrief = "brief"
	// SessionFilingEvidenceFirstMessage: the chat had just begun, so its
	// first message was all there was. The filer judges it again once its
	// brief is written.
	SessionFilingEvidenceFirstMessage = "first_message"
	// SessionFilingEvidenceNone: neither a message of a person's nor a brief.
	SessionFilingEvidenceNone = "none"
	// SessionFilingEvidenceName: the chat's name, its folder and the repos it
	// changed. Only filings from before the filer read messages carry it: a
	// name alone was right for about two chats in five.
	SessionFilingEvidenceName = "name"
)

// SessionFilingEvidenceKinds lists every kind of evidence.
var SessionFilingEvidenceKinds = []string{SessionFilingEvidenceMessages, SessionFilingEvidenceMessagesAndBrief, SessionFilingEvidenceBrief,
	SessionFilingEvidenceFirstMessage, SessionFilingEvidenceNone, SessionFilingEvidenceName}

// What a person wanted done in a chat.
const (
	ChatKindBuild   = "build"
	ChatKindFix     = "fix"
	ChatKindAsk     = "ask"
	ChatKindFindOut = "find_out"
	ChatKindOperate = "operate"
	ChatKindDecide  = "decide"
	ChatKindErrand  = "errand"
	ChatKindCreate  = "create"
)

// ChatKindInfo describes one kind of chat.
type ChatKindInfo struct {
	Kind    string `json:"kind"`
	Meaning string `json:"meaning"`
}

// ChatKinds lists every kind of chat, as the filer's model is told them.
var ChatKinds = []ChatKindInfo{
	{ChatKindBuild, "a new or changed thing"},
	{ChatKindFix, "something is broken"},
	{ChatKindAsk, "a quick question or an opinion"},
	{ChatKindFindOut, "why or what happened, or research across sources"},
	{ChatKindOperate, "run, set up, clean up or check on something that exists"},
	{ChatKindDecide, "plan, compare options or review"},
	{ChatKindErrand, "a task in the person's life"},
	{ChatKindCreate, "pictures, models, music or writing"},
}

func chatKindKnown(kind string) bool {
	for _, info := range ChatKinds {
		if info.Kind == kind {
			return true
		}
	}
	return false
}

// SessionFiling is one judgment of one session.
type SessionFiling struct {
	ID        string `json:"id"`
	SessionID string `json:"session_id"`
	// SessionLabel is the session's name when it was judged, for display only.
	SessionLabel string `json:"session_label"`
	Evidence     string `json:"evidence"`
	// Goal is the brief's overall goal as judged; "" when the session had no brief.
	Goal string `json:"goal"`
	// PersonMessageCount is how many messages the person had written in the
	// chat when it was judged.
	PersonMessageCount int64 `json:"person_message_count"`
	// RepoStoreIDs are the repos the session moved refs in, by repo-store's id.
	RepoStoreIDs []int64 `json:"repo_store_ids"`
	// ProjectID is the project the model picked; "" when none fits.
	ProjectID string `json:"project_id"`
	// Confidence is the model's odds, 0 to 1, that ProjectID is right.
	Confidence float64 `json:"confidence"`
	// Unsure marks a filed session whose Confidence was under the filer's
	// limit: filed as the best guess, for a person to confirm or move.
	Unsure bool `json:"unsure"`
	// RunnerUpProjectID is the project the model would have picked had
	// ProjectID been wrong; "" when no other came close.
	RunnerUpProjectID string `json:"runner_up_project_id"`
	// ChatKind is one of ChatKinds; "" on a filing from before kinds were
	// recorded and on a chat with no aim.
	ChatKind string `json:"chat_kind"`
	Why      string `json:"why"`
	// Model is the model that answered; "" when no model was asked.
	Model  string `json:"model"`
	Status string `json:"status"`
	// LinkID is the link a filed or accepted filing made or found; 0 otherwise.
	LinkID int64 `json:"link_id"`
	// FiledProjectID is the project of LinkID: ProjectID when the filer
	// filed, the person's choice when they accepted.
	FiledProjectID string `json:"filed_project_id"`
	CreatedBy      string `json:"created_by"`
	CreatedAt      int64  `json:"created_at"`
	DecidedBy      string `json:"decided_by"`
	DecidedAt      int64  `json:"decided_at"`
}

// SessionFilerFailure is one session a pass could not judge.
type SessionFilerFailure struct {
	SessionID string `json:"session_id"`
	Error     string `json:"error"`
}

// SessionFilerReport says what one pass saw and did.
type SessionFilerReport struct {
	// Since is the start of the window, unix seconds.
	Since int64 `json:"since"`
	// ChatSessions is how many chats llm-bridge-server changed in the window.
	ChatSessions int `json:"chat_sessions"`
	// FiledByOthers counts chats in the window a person or another agent
	// filed. The filer judges those once, for their kind, and leaves the link alone.
	FiledByOthers int `json:"filed_by_others"`
	// AlreadyJudged counts chats the filer judged before with no reason to
	// judge them again, by the status of that filing.
	AlreadyJudged map[string]int `json:"already_judged"`
	// Skipped counts sessions the filer does not file, by reason.
	Skipped map[string]int `json:"skipped"`
	// WaitingForABrief counts chats with no brief yet that changed too
	// recently to be judged without one.
	WaitingForABrief int `json:"waiting_for_a_brief"`
	// Judged are the filings this pass made.
	Judged []SessionFiling `json:"judged"`
	// Failed are the sessions this pass could not judge; a later pass tries again.
	Failed []SessionFilerFailure `json:"failed"`
	// Remaining counts chats the pass did not look at because it had reached
	// its limit; some of them may need no judging.
	Remaining int `json:"remaining"`
}

// SessionsWithNothingToFileAnswer is GET /session-filings/sessions-with-nothing-to-file.
type SessionsWithNothingToFileAnswer struct {
	SessionIDs []string `json:"session_ids"`
}

const sessionFilingColumns = `number, session_id, session_label, evidence, goal, person_message_count, repo_store_ids, project_number, confidence, unsure, runner_up_project_number, chat_kind, why, model, status, link_id, filed_project_number, created_by, created_at, decided_by, decided_at`

func scanSessionFiling(row scanner) (SessionFiling, error) {
	var filing SessionFiling
	var number int64
	var repoStoreIDs []byte
	var projectNumber, runnerUpProjectNumber, filedProjectNumber sql.NullInt64
	if err := row.Scan(&number, &filing.SessionID, &filing.SessionLabel, &filing.Evidence, &filing.Goal, &filing.PersonMessageCount, &repoStoreIDs, &projectNumber,
		&filing.Confidence, &filing.Unsure, &runnerUpProjectNumber, &filing.ChatKind, &filing.Why, &filing.Model, &filing.Status, &filing.LinkID, &filedProjectNumber, &filing.CreatedBy,
		&filing.CreatedAt, &filing.DecidedBy, &filing.DecidedAt); err != nil {
		return SessionFiling{}, err
	}
	filing.ID = postgresstorage.FormatRecordID(SessionFilingIDPrefix, number)
	filing.ProjectID = projectIDOf(projectNumber)
	filing.RunnerUpProjectID = projectIDOf(runnerUpProjectNumber)
	filing.FiledProjectID = projectIDOf(filedProjectNumber)
	if err := json.Unmarshal(repoStoreIDs, &filing.RepoStoreIDs); err != nil {
		return SessionFiling{}, fmt.Errorf("session filing %s: repo_store_ids %q: %w", filing.ID, repoStoreIDs, err)
	}
	if filing.RepoStoreIDs == nil {
		filing.RepoStoreIDs = []int64{}
	}
	return filing, nil
}

// insertLinkOrFindIt writes a link inside a transaction, or returns the link
// already there when the project owns the entity.
func insertLinkOrFindIt(transaction *sql.Tx, link Link) (Link, error) {
	created, inserted, err := insertLink(transaction, link)
	if err != nil || inserted {
		return created, err
	}
	number, err := projectNumberOf(link.ProjectID)
	if err != nil {
		return Link{}, err
	}
	return scanLink(transaction.QueryRow(`SELECT `+linkColumns+` FROM project_links WHERE project_number = $1 AND entity_type = $2 AND entity_ref = $3`,
		number, link.EntityType, link.EntityRef))
}

// sessionFilingLinkNote is the note on a link the filer made: why, how sure,
// and the filing that holds the rest.
func sessionFilingLinkNote(filing SessionFiling) string {
	return fmt.Sprintf("%s (%d%% sure, %s)", filing.Why, int(filing.Confidence*100+0.5), filing.ID)
}

// RecordSessionFiling stores one judgment. With status filed it also files the
// session under filing.ProjectID in the same transaction, so no link of the
// filer's exists without the judgment behind it. The filer's own link always
// says what its newest judgment says: one it made before goes when it now files
// the session elsewhere, finds no project for it or finds nothing to file. A
// session someone else has filed is theirs: the judgment is recorded as
// left_as_filed and no link changes. The session's earlier proposal that
// nobody decided on becomes superseded.
func (store *Store) RecordSessionFiling(filing SessionFiling) (SessionFiling, error) {
	if !contains(SessionFilingStatuses, filing.Status) || !contains(SessionFilingEvidenceKinds, filing.Evidence) {
		return SessionFiling{}, fmt.Errorf("%w: a session filing needs a known status and evidence, got %q and %q", ErrInvalid, filing.Status, filing.Evidence)
	}
	if filing.ChatKind != "" && !chatKindKnown(filing.ChatKind) {
		return SessionFiling{}, fmt.Errorf("%w: %q is not a kind of chat", ErrInvalid, filing.ChatKind)
	}
	if filing.SessionID == "" {
		return SessionFiling{}, fmt.Errorf("%w: a session filing needs a session id", ErrInvalid)
	}
	if filing.RepoStoreIDs == nil {
		filing.RepoStoreIDs = []int64{}
	}
	repoStoreIDs, err := json.Marshal(filing.RepoStoreIDs)
	if err != nil {
		return SessionFiling{}, err
	}
	err = store.inTransaction(func(transaction *sql.Tx) error {
		now := store.now().Unix()
		filing.CreatedAt = now
		projectNumber, err := nullableProjectNumber(filing.ProjectID)
		if err != nil {
			return err
		}
		runnerUpProjectNumber, err := nullableProjectNumber(filing.RunnerUpProjectID)
		if err != nil {
			return err
		}
		if filing.CreatedBy == SessionFilerName {
			// Asked here and not only when the pass chose its sessions: someone
			// may file the chat while the model is answering.
			var filedBySomeoneElse bool
			if err := transaction.QueryRow(`SELECT EXISTS (SELECT 1 FROM project_links WHERE entity_type = $1 AND entity_ref = $2 AND created_by <> $3)`,
				EntitySession, filing.SessionID, SessionFilerName).Scan(&filedBySomeoneElse); err != nil {
				return err
			}
			if filedBySomeoneElse {
				filing.Status, filing.Unsure = SessionFilingLeftAsFiled, false
			}
		}
		if filing.Status == SessionFilingFiled {
			if err := refuseChatUnderAnArea(transaction, filing.ProjectID); err != nil {
				return err
			}
		}
		if _, err := transaction.Exec(`UPDATE session_filings SET status = $1, decided_by = $2, decided_at = $3 WHERE session_id = $4 AND status = $5`,
			SessionFilingSuperseded, filing.CreatedBy, now, filing.SessionID, SessionFilingProposed); err != nil {
			return err
		}
		var number int64
		if err := transaction.QueryRow(`INSERT INTO session_filings (session_id, session_label, evidence, goal, person_message_count, repo_store_ids, project_number, confidence,
			unsure, runner_up_project_number, chat_kind, why, model, status, created_by, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16) RETURNING number`,
			filing.SessionID, filing.SessionLabel, filing.Evidence, filing.Goal, filing.PersonMessageCount, string(repoStoreIDs), projectNumber, filing.Confidence,
			filing.Unsure, runnerUpProjectNumber, filing.ChatKind, filing.Why, filing.Model, filing.Status, filing.CreatedBy, now).Scan(&number); err != nil {
			return err
		}
		filing.ID = postgresstorage.FormatRecordID(SessionFilingIDPrefix, number)
		if filing.Status == SessionFilingLeftAsFiled {
			return nil
		}
		if filing.CreatedBy == SessionFilerName {
			filed := filing.Status == SessionFilingFiled
			if _, err := transaction.Exec(`DELETE FROM project_links WHERE entity_type = $1 AND entity_ref = $2 AND created_by = $3 AND NOT ($4 AND project_number IS NOT DISTINCT FROM $5)`,
				EntitySession, filing.SessionID, SessionFilerName, filed, projectNumber); err != nil {
				return err
			}
		}
		if filing.Status != SessionFilingFiled {
			return nil
		}
		// The link's note names the filing, so the filing is written first and
		// told its link after, in the same transaction.
		link, err := insertLinkOrFindIt(transaction, Link{ProjectID: filing.ProjectID, EntityType: EntitySession, EntityRef: filing.SessionID,
			Label: filing.SessionLabel, Note: sessionFilingLinkNote(filing), CreatedBy: filing.CreatedBy, CreatedAt: now})
		if err != nil {
			return err
		}
		if link.CreatedBy == SessionFilerName {
			// A link it found is its own from an earlier judgment: the note
			// names the judgment that stands now.
			if _, err := transaction.Exec(`UPDATE project_links SET label = $1, note = $2 WHERE id = $3`, filing.SessionLabel, sessionFilingLinkNote(filing), link.ID); err != nil {
				return err
			}
		}
		_, err = transaction.Exec(`UPDATE session_filings SET link_id = $1, filed_project_number = $2 WHERE number = $3`, link.ID, projectNumber, number)
		return err
	})
	if err != nil {
		return SessionFiling{}, err
	}
	return store.SessionFiling(filing.ID)
}

// SessionFiling returns one session filing.
func (store *Store) SessionFiling(id string) (SessionFiling, error) {
	return sessionFilingOn(store.database, id, false)
}

func sessionFilingOn(handle queryer, id string, forUpdate bool) (SessionFiling, error) {
	number, ok := recordNumberOf(SessionFilingIDPrefix, id)
	if !ok {
		return SessionFiling{}, fmt.Errorf("session filing %s: %w", id, ErrNotFound)
	}
	query := `SELECT ` + sessionFilingColumns + ` FROM session_filings WHERE number = $1`
	if forUpdate {
		query += ` FOR UPDATE`
	}
	filing, err := scanSessionFiling(handle.QueryRow(query, number))
	if errors.Is(err, sql.ErrNoRows) {
		return SessionFiling{}, fmt.Errorf("session filing %s: %w", id, ErrNotFound)
	}
	return filing, err
}

// SessionFilingFilter narrows SessionFilings. Zero fields do not filter.
type SessionFilingFilter struct {
	Status    string
	SessionID string
	// ProjectID matches the project picked or the project filed under.
	ProjectID string
	// Limit caps the rows; 0 means no cap.
	Limit int
}

// SessionFilings lists session filings, newest first.
func (store *Store) SessionFilings(filter SessionFilingFilter) ([]SessionFiling, error) {
	if filter.Status != "" && !contains(SessionFilingStatuses, filter.Status) {
		return nil, fmt.Errorf("%w: status %q is not one of %s", ErrInvalid, filter.Status, strings.Join(SessionFilingStatuses, ", "))
	}
	var conditions []string
	var arguments []any
	placeholder := func(value any) string {
		arguments = append(arguments, value)
		return "$" + strconv.Itoa(len(arguments))
	}
	if filter.Status != "" {
		conditions = append(conditions, "status = "+placeholder(filter.Status))
	}
	if filter.SessionID != "" {
		conditions = append(conditions, "session_id = "+placeholder(filter.SessionID))
	}
	if filter.ProjectID != "" {
		projectNumber, ok := recordNumberOf(ProjectIDPrefix, filter.ProjectID)
		if !ok {
			return []SessionFiling{}, nil
		}
		number := placeholder(projectNumber)
		conditions = append(conditions, "(project_number = "+number+" OR filed_project_number = "+number+")")
	}
	query := `SELECT ` + sessionFilingColumns + ` FROM session_filings`
	if len(conditions) > 0 {
		query += " WHERE " + strings.Join(conditions, " AND ")
	}
	query += " ORDER BY number DESC"
	if filter.Limit > 0 {
		query += " LIMIT " + placeholder(filter.Limit)
	}
	return store.querySessionFilings(query, arguments...)
}

func (store *Store) querySessionFilings(query string, arguments ...any) ([]SessionFiling, error) {
	rows, err := store.database.Query(query, arguments...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	filings := []SessionFiling{}
	for rows.Next() {
		filing, err := scanSessionFiling(rows)
		if err != nil {
			return nil, err
		}
		filings = append(filings, filing)
	}
	return filings, rows.Err()
}

// LatestSessionFilings returns each judged session's newest filing, by
// session id.
func (store *Store) LatestSessionFilings() (map[string]SessionFiling, error) {
	filings, err := store.querySessionFilings(`SELECT ` + sessionFilingColumns + ` FROM session_filings
		WHERE number IN (SELECT MAX(number) FROM session_filings GROUP BY session_id)`)
	if err != nil {
		return nil, err
	}
	latest := make(map[string]SessionFiling, len(filings))
	for _, filing := range filings {
		latest[filing.SessionID] = filing
	}
	return latest, nil
}

// SessionsWithNothingToFile lists the sessions whose newest filing found
// nothing to file. A session judged from its first message alone is left out:
// it is judged again once its first turn ends, and "hi" may open real work.
func (store *Store) SessionsWithNothingToFile() ([]string, error) {
	rows, err := store.database.Query(`SELECT session_id FROM session_filings WHERE number IN (SELECT MAX(number) FROM session_filings GROUP BY session_id)
		AND status = $1 AND evidence <> $2 ORDER BY number DESC`, SessionFilingNothingToFile, SessionFilingEvidenceFirstMessage)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sessionIDs := []string{}
	for rows.Next() {
		var sessionID string
		if err := rows.Scan(&sessionID); err != nil {
			return nil, err
		}
		sessionIDs = append(sessionIDs, sessionID)
	}
	return sessionIDs, rows.Err()
}

// undecidedSessionFiling locks a filing a person may still decide: a
// proposal, or a session the filer filed whose link still stands. Any other,
// and one a newer judgment has replaced, is a conflict.
func undecidedSessionFiling(transaction *sql.Tx, id string) (SessionFiling, error) {
	filing, err := sessionFilingOn(transaction, id, true)
	if err != nil {
		return SessionFiling{}, err
	}
	if filing.Status == SessionFilingProposed {
		return filing, nil
	}
	if filing.Status != SessionFilingFiled {
		return SessionFiling{}, fmt.Errorf("%w: session filing %s is already %s", ErrConflict, id, filing.Status)
	}
	number, _ := recordNumberOf(SessionFilingIDPrefix, id)
	var newest int64
	if err := transaction.QueryRow(`SELECT MAX(number) FROM session_filings WHERE session_id = $1`, filing.SessionID).Scan(&newest); err != nil {
		return SessionFiling{}, err
	}
	if newest != number {
		return SessionFiling{}, fmt.Errorf("%w: the session was judged again since %s, as %s", ErrConflict, id, postgresstorage.FormatRecordID(SessionFilingIDPrefix, newest))
	}
	var stands bool
	if err := transaction.QueryRow(`SELECT EXISTS (SELECT 1 FROM project_links WHERE id = $1 AND created_by = $2)`, filing.LinkID, SessionFilerName).Scan(&stands); err != nil {
		return SessionFiling{}, err
	}
	if !stands {
		return SessionFiling{}, fmt.Errorf("%w: the link session filing %s made is gone, so someone has moved or unfiled the session since", ErrConflict, id)
	}
	return filing, nil
}

// AcceptSessionFiling files a session under projectID as a person's decision
// and records who decided: a proposal's session, or one the filer filed, which
// is confirmed where it is or moved. The link is the person's from then on, so
// the filer leaves it alone. The caller has checked the session with
// llm-bridge-server and passes its name as label. A filing already decided is
// a conflict.
func (store *Store) AcceptSessionFiling(id, projectID, decidedBy, label string) (SessionFiling, Link, error) {
	var link Link
	err := store.inTransaction(func(transaction *sql.Tx) error {
		filing, err := undecidedSessionFiling(transaction, id)
		if err != nil {
			return err
		}
		projectNumber, ok := recordNumberOf(ProjectIDPrefix, projectID)
		if !ok {
			return fmt.Errorf("%w: project_id %q names no project", ErrInvalid, projectID)
		}
		if err := refuseChatUnderAnArea(transaction, projectID); err != nil {
			return err
		}
		if _, err := transaction.Exec(`DELETE FROM project_links WHERE entity_type = $1 AND entity_ref = $2 AND created_by = $3`,
			EntitySession, filing.SessionID, SessionFilerName); err != nil {
			return err
		}
		now := store.now().Unix()
		link, err = insertLinkOrFindIt(transaction, Link{ProjectID: projectID, EntityType: EntitySession, EntityRef: filing.SessionID, Label: label,
			Note: "accepted " + filing.ID, CreatedBy: decidedBy, CreatedAt: now})
		if err != nil {
			return err
		}
		filingNumber, _ := recordNumberOf(SessionFilingIDPrefix, id)
		_, err = transaction.Exec(`UPDATE session_filings SET status = $1, link_id = $2, filed_project_number = $3, decided_by = $4, decided_at = $5 WHERE number = $6`,
			SessionFilingAccepted, link.ID, projectNumber, decidedBy, now, filingNumber)
		return err
	})
	if err != nil {
		return SessionFiling{}, Link{}, err
	}
	filing, err := store.SessionFiling(id)
	return filing, link, err
}

// DismissSessionFiling records that a person said to leave the session
// unfiled, and removes the link the filer made for it. A filing already
// decided is a conflict.
func (store *Store) DismissSessionFiling(id, decidedBy string) (SessionFiling, error) {
	err := store.inTransaction(func(transaction *sql.Tx) error {
		filing, err := undecidedSessionFiling(transaction, id)
		if err != nil {
			return err
		}
		if _, err := transaction.Exec(`DELETE FROM project_links WHERE entity_type = $1 AND entity_ref = $2 AND created_by = $3`,
			EntitySession, filing.SessionID, SessionFilerName); err != nil {
			return err
		}
		number, _ := recordNumberOf(SessionFilingIDPrefix, id)
		_, err = transaction.Exec(`UPDATE session_filings SET status = $1, decided_by = $2, decided_at = $3 WHERE number = $4`,
			SessionFilingDismissed, decidedBy, store.now().Unix(), number)
		return err
	})
	if err != nil {
		return SessionFiling{}, err
	}
	return store.SessionFiling(id)
}

// SupersedeProposedSessionFilings closes a session's undecided proposals
// because someone filed the session directly.
func (store *Store) SupersedeProposedSessionFilings(sessionID, decidedBy string) error {
	_, err := store.database.Exec(`UPDATE session_filings SET status = $1, decided_by = $2, decided_at = $3 WHERE session_id = $4 AND status = $5`,
		SessionFilingSuperseded, decidedBy, store.now().Unix(), sessionID, SessionFilingProposed)
	return err
}

func (handlers *Handlers) ListSessionFilings(writer http.ResponseWriter, request *http.Request) {
	query := request.URL.Query()
	for name := range query {
		if !contains([]string{"status", "session_id", "project_id", "limit"}, name) {
			writeError(writer, fmt.Errorf("%w: unknown parameter %q; this route takes status, session_id, project_id and limit", ErrInvalid, name))
			return
		}
	}
	filter := SessionFilingFilter{Status: query.Get("status"), SessionID: query.Get("session_id"), ProjectID: query.Get("project_id")}
	if raw := query.Get("limit"); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit < 1 {
			writeError(writer, fmt.Errorf("%w: limit must be a positive whole number", ErrInvalid))
			return
		}
		filter.Limit = limit
	}
	filings, err := handlers.Store.SessionFilings(filter)
	if err != nil {
		writeError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, map[string]any{"session_filings": filings})
}

// ListSessionsWithNothingToFile is GET /session-filings/sessions-with-nothing-to-file:
// ids only, for a list of chats to fold those away.
func (handlers *Handlers) ListSessionsWithNothingToFile(writer http.ResponseWriter, _ *http.Request) {
	sessionIDs, err := handlers.Store.SessionsWithNothingToFile()
	if err != nil {
		writeError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, SessionsWithNothingToFileAnswer{SessionIDs: sessionIDs})
}

func (handlers *Handlers) AcceptSessionFiling(writer http.ResponseWriter, request *http.Request) {
	fields, err := decodeFields(request, "decided_by", "project_id")
	if err != nil {
		writeError(writer, err)
		return
	}
	var decidedBy, projectID string
	for name, target := range map[string]*string{"decided_by": &decidedBy, "project_id": &projectID} {
		value, err := stringField(fields, name)
		if err != nil {
			writeError(writer, err)
			return
		}
		if value != nil {
			*target = strings.TrimSpace(*value)
		}
	}
	filing, err := handlers.Store.SessionFiling(request.PathValue("session_filing_id"))
	if err != nil {
		writeError(writer, err)
		return
	}
	if filing.Status != SessionFilingProposed && filing.Status != SessionFilingFiled {
		writeError(writer, fmt.Errorf("%w: session filing %s is already %s", ErrConflict, filing.ID, filing.Status))
		return
	}
	if projectID == "" {
		projectID = filing.ProjectID
	}
	if projectID == "" {
		writeError(writer, fmt.Errorf("%w: session filing %s proposes no project, so project_id is required", ErrInvalid, filing.ID))
		return
	}
	// Every link is checked with its owner before it is written.
	label, err := handlers.Owners.Label(request.Context(), EntitySession, filing.SessionID)
	if err != nil {
		writeError(writer, err)
		return
	}
	accepted, link, err := handlers.Store.AcceptSessionFiling(filing.ID, projectID, decidedBy, label)
	if err != nil {
		writeError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, map[string]any{"session_filing": accepted, "link": link})
}

func (handlers *Handlers) DismissSessionFiling(writer http.ResponseWriter, request *http.Request) {
	fields, err := decodeFields(request, "decided_by")
	if err != nil {
		writeError(writer, err)
		return
	}
	decidedBy, err := stringField(fields, "decided_by")
	if err != nil {
		writeError(writer, err)
		return
	}
	if decidedBy == nil {
		empty := ""
		decidedBy = &empty
	}
	dismissed, err := handlers.Store.DismissSessionFiling(request.PathValue("session_filing_id"), strings.TrimSpace(*decidedBy))
	if err != nil {
		writeError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, dismissed)
}
