package projects

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// What session teams keep: the messages sessions wrote to each other, what a
// person said of a chat's place, and what the model said of it.

// sessionToSessionMessage is a message one session's agent wrote into another
// session.
type sessionToSessionMessage struct {
	EventID            int64
	SessionID          string
	WrittenBySessionID string
	IsOpening          bool
	SaysItManages      bool
	OpeningWords       string
	SentAt             int64
}

// newSessionToSessionMessage reads what a team needs of one such message.
func newSessionToSessionMessage(sessionID, writtenBySessionID, text string, eventID, sentAt int64, isOpening bool) sessionToSessionMessage {
	return sessionToSessionMessage{EventID: eventID, SessionID: sessionID, WrittenBySessionID: writtenBySessionID, IsOpening: isOpening,
		SaysItManages: saysTheWriterManagesIt(text), OpeningWords: firstCharacters(oneLine(text), openingWordsKept), SentAt: sentAt}
}

// recordSessionToSessionMessages keeps messages, each once.
func recordSessionToSessionMessages(transaction *sql.Tx, messages []sessionToSessionMessage) error {
	for _, message := range messages {
		if _, err := transaction.Exec(`INSERT INTO session_to_session_messages (event_id, session_id, written_by_session_id, is_opening, says_it_manages, opening_words, sent_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT (event_id) DO NOTHING`, message.EventID, message.SessionID, message.WrittenBySessionID,
			message.IsOpening, message.SaysItManages, message.OpeningWords, message.SentAt); err != nil {
			return fmt.Errorf("record that session %s wrote to %s: %w", message.WrittenBySessionID, message.SessionID, err)
		}
	}
	return nil
}

// sessionMessagesByReceiver adds up what sessions wrote to each other, by who
// received it, the writers in the order of their first message.
func (store *Store) sessionMessagesByReceiver(ctx context.Context) (map[string][]sessionMessagesFrom, error) {
	rows, err := store.database.QueryContext(ctx, `SELECT session_id, written_by_session_id, event_id, is_opening, says_it_manages, opening_words, sent_at
		FROM session_to_session_messages ORDER BY event_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	messages := map[string][]sessionMessagesFrom{}
	for rows.Next() {
		var message sessionToSessionMessage
		if err := rows.Scan(&message.SessionID, &message.WrittenBySessionID, &message.EventID, &message.IsOpening, &message.SaysItManages, &message.OpeningWords, &message.SentAt); err != nil {
			return nil, err
		}
		writers := messages[message.SessionID]
		place := -1
		for index := range writers {
			if writers[index].WrittenBySessionID == message.WrittenBySessionID {
				place = index
			}
		}
		if place < 0 {
			writers = append(writers, sessionMessagesFrom{WrittenBySessionID: message.WrittenBySessionID})
			place = len(writers) - 1
			messages[message.SessionID] = writers
		}
		from := &writers[place]
		from.Messages++
		if message.SaysItManages {
			if from.Managing == 0 {
				from.FirstManaging = message
			}
			from.Managing++
		}
		if message.IsOpening {
			from.Opening = &message
		}
	}
	return messages, rows.Err()
}

// lastWrittenAt is when a person or another session last wrote in each chat.
func (store *Store) lastWrittenAt(ctx context.Context, sessionIDs []string) (map[string]int64, error) {
	rows, err := store.database.QueryContext(ctx, `SELECT session_id, max(sent_at) FROM (
			SELECT session_id, sent_at FROM person_responses WHERE session_id = ANY($1)
			UNION ALL SELECT session_id, sent_at FROM session_to_session_messages WHERE session_id = ANY($1)
		) written GROUP BY session_id`, sessionIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	written := map[string]int64{}
	for rows.Next() {
		var sessionID string
		var at int64
		if err := rows.Scan(&sessionID, &at); err != nil {
			return nil, err
		}
		written[sessionID] = at
	}
	return written, rows.Err()
}

// openingRequest is the first message a person wrote in a chat, "" for none.
func (store *Store) openingRequest(ctx context.Context, sessionID string) (string, error) {
	var text string
	err := store.database.QueryRowContext(ctx, `SELECT text FROM person_responses WHERE session_id = $1 AND `+writtenByThePerson+` ORDER BY event_id LIMIT 1`, sessionID).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return firstCharacters(strings.TrimSpace(text), openingWordsKept), err
}

// What a person can say of a chat's place.
const (
	SessionTeamAnswerPartOf      = "part_of"
	SessionTeamAnswerNotPartOf   = "not_part_of"
	SessionTeamAnswerNotFinished = "not_finished"
	// SessionTeamAnswerWithdrawn takes the last answer about the same pair
	// back, so the records decide again.
	SessionTeamAnswerWithdrawn = "withdrawn"
)

// SessionTeamAnswers lists every answer.
var SessionTeamAnswers = []string{SessionTeamAnswerPartOf, SessionTeamAnswerNotPartOf, SessionTeamAnswerNotFinished, SessionTeamAnswerWithdrawn}

// SessionTeamDecision is a person's word on whether a chat works for a lead,
// or, with no lead, on whether it is finished.
type SessionTeamDecision struct {
	// Number orders decisions: a later one has a higher number.
	Number        int64  `json:"number"`
	SessionID     string `json:"session_id"`
	LeadSessionID string `json:"lead_session_id"`
	// Answer is one of session_team_answers.
	Answer    string `json:"answer"`
	DecidedBy string `json:"decided_by"`
	DecidedAt int64  `json:"decided_at"`
}

// RecordSessionTeamDecision adds a person's word. Every one is kept, and the
// newest of a pair stands.
func (store *Store) RecordSessionTeamDecision(decision SessionTeamDecision) (SessionTeamDecision, error) {
	decision.DecidedBy = strings.TrimSpace(decision.DecidedBy)
	namesALead := decision.Answer == SessionTeamAnswerPartOf || decision.Answer == SessionTeamAnswerNotPartOf
	switch {
	case !contains(SessionTeamAnswers, decision.Answer):
		return SessionTeamDecision{}, fmt.Errorf("%w: answer must be one of %s", ErrInvalid, strings.Join(SessionTeamAnswers, ", "))
	case decision.SessionID == "" || decision.DecidedBy == "":
		return SessionTeamDecision{}, fmt.Errorf("%w: a decision needs session_id and decided_by", ErrInvalid)
	case namesALead && decision.LeadSessionID == "":
		return SessionTeamDecision{}, fmt.Errorf("%w: %s needs lead_session_id", ErrInvalid, decision.Answer)
	case decision.Answer == SessionTeamAnswerNotFinished && decision.LeadSessionID != "":
		return SessionTeamDecision{}, fmt.Errorf("%w: not_finished is about the chat alone, so it takes no lead_session_id", ErrInvalid)
	case decision.SessionID == decision.LeadSessionID:
		return SessionTeamDecision{}, fmt.Errorf("%w: a chat cannot work for itself", ErrInvalid)
	}
	decision.DecidedAt = store.now().Unix()
	err := store.database.QueryRow(`INSERT INTO session_team_decisions (session_id, lead_session_id, answer, decided_by, decided_at)
		VALUES ($1, $2, $3, $4, $5) RETURNING number`, decision.SessionID, decision.LeadSessionID, decision.Answer, decision.DecidedBy, decision.DecidedAt).Scan(&decision.Number)
	return decision, err
}

// standingSessionTeamDecisions are the newest decision of every pair, by
// session, without the ones taken back.
func (store *Store) standingSessionTeamDecisions(ctx context.Context) (map[string][]SessionTeamDecision, error) {
	rows, err := store.database.QueryContext(ctx, `SELECT DISTINCT ON (session_id, lead_session_id) number, session_id, lead_session_id, answer, decided_by, decided_at
		FROM session_team_decisions ORDER BY session_id, lead_session_id, number DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	decisions := map[string][]SessionTeamDecision{}
	for rows.Next() {
		var decision SessionTeamDecision
		if err := rows.Scan(&decision.Number, &decision.SessionID, &decision.LeadSessionID, &decision.Answer, &decision.DecidedBy, &decision.DecidedAt); err != nil {
			return nil, err
		}
		if decision.Answer != SessionTeamAnswerWithdrawn {
			decisions[decision.SessionID] = append(decisions[decision.SessionID], decision)
		}
	}
	return decisions, rows.Err()
}

// sessionTeamJudgement is what the model said of one session.
type sessionTeamJudgement struct {
	SessionID string
	Title     string
	Role      string
	Finished  bool
	DoingNow  string
	// LeadSessionID and Confidence are its guess at the lead, for a chat no
	// record places.
	LeadSessionID string
	Confidence    float64
	Why           string
	Model         string
	// JudgedAt is when the list it first said this of was read, and
	// ConfirmedAt the newest list it said the same of.
	JudgedAt    int64
	ConfirmedAt int64
}

// saysTheSameAs leaves out the words that change from call to call without
// the answer changing.
func (judgement sessionTeamJudgement) saysTheSameAs(earlier sessionTeamJudgement) bool {
	return judgement.Title == earlier.Title && judgement.Role == earlier.Role && judgement.Finished == earlier.Finished && judgement.DoingNow == earlier.DoingNow &&
		judgement.LeadSessionID == earlier.LeadSessionID && judgement.Confidence == earlier.Confidence && judgement.Model == earlier.Model
}

// sessionTeamJudgements is the newest judgement of every session.
func (store *Store) sessionTeamJudgements(ctx context.Context) (map[string]sessionTeamJudgement, error) {
	rows, err := store.database.QueryContext(ctx, `SELECT DISTINCT ON (session_id) session_id, title, role, finished, doing_now, lead_session_id, confidence, why, model, judged_at, confirmed_at
		FROM session_team_judgements ORDER BY session_id, number DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	judgements := map[string]sessionTeamJudgement{}
	for rows.Next() {
		var judgement sessionTeamJudgement
		if err := rows.Scan(&judgement.SessionID, &judgement.Title, &judgement.Role, &judgement.Finished, &judgement.DoingNow, &judgement.LeadSessionID,
			&judgement.Confidence, &judgement.Why, &judgement.Model, &judgement.JudgedAt, &judgement.ConfirmedAt); err != nil {
			return nil, err
		}
		judgements[judgement.SessionID] = judgement
	}
	return judgements, rows.Err()
}

// SessionTeamPass is one look at the list of open chats.
type SessionTeamPass struct {
	// OpenListDigest stands for what the list held.
	OpenListDigest string `json:"open_list_digest"`
	ChatsShown     int    `json:"chats_shown"`
	// ChatsChanged is how many of them the model answered something new of.
	ChatsChanged int    `json:"chats_changed"`
	Model        string `json:"model"`
	// Error is why the look failed, "" when it did not.
	Error string `json:"error"`
	RanAt int64  `json:"ran_at"`
}

// newestSessionTeamPass is the last look, and false before the first.
func (store *Store) newestSessionTeamPass(ctx context.Context) (SessionTeamPass, bool, error) {
	var pass SessionTeamPass
	err := store.database.QueryRowContext(ctx, `SELECT open_list_digest, chats_shown, chats_changed, model, error, ran_at FROM session_team_passes ORDER BY number DESC LIMIT 1`).
		Scan(&pass.OpenListDigest, &pass.ChatsShown, &pass.ChatsChanged, &pass.Model, &pass.Error, &pass.RanAt)
	if errors.Is(err, sql.ErrNoRows) {
		return SessionTeamPass{}, false, nil
	}
	return pass, err == nil, err
}

// recordSessionTeamPass keeps a look and what it found, in one transaction: a
// row for each answer that changed, and the time on each that did not. It
// answers the pass with how many changed.
func (store *Store) recordSessionTeamPass(ctx context.Context, pass SessionTeamPass, judgements []sessionTeamJudgement) (SessionTeamPass, error) {
	earlier, err := store.sessionTeamJudgements(ctx)
	if err != nil {
		return pass, err
	}
	err = store.inTransaction(func(transaction *sql.Tx) error {
		pass.ChatsChanged = 0
		for _, judgement := range judgements {
			if last, judged := earlier[judgement.SessionID]; judged && judgement.saysTheSameAs(last) {
				if _, err := transaction.Exec(`UPDATE session_team_judgements SET confirmed_at = $2
					WHERE number = (SELECT max(number) FROM session_team_judgements WHERE session_id = $1)`, judgement.SessionID, judgement.ConfirmedAt); err != nil {
					return err
				}
				continue
			}
			pass.ChatsChanged++
			if _, err := transaction.Exec(`INSERT INTO session_team_judgements (session_id, title, role, finished, doing_now, lead_session_id, confidence, why, model, judged_at, confirmed_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`, judgement.SessionID, judgement.Title, judgement.Role, judgement.Finished, judgement.DoingNow,
				judgement.LeadSessionID, judgement.Confidence, judgement.Why, judgement.Model, judgement.JudgedAt, judgement.ConfirmedAt); err != nil {
				return err
			}
		}
		_, err := transaction.Exec(`INSERT INTO session_team_passes (open_list_digest, chats_shown, chats_changed, model, error, ran_at) VALUES ($1, $2, $3, $4, $5, $6)`,
			pass.OpenListDigest, pass.ChatsShown, pass.ChatsChanged, pass.Model, pass.Error, pass.RanAt)
		return err
	})
	return pass, err
}
