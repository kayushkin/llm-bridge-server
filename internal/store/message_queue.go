package store

import (
	"database/sql"
	"encoding/json"
	"errors"
)

type QueuedMessage struct {
	Message           string `json:"message"`
	SenderPrincipalID string `json:"sender_principal_id"`
	// SenderSessionID is the session whose agent wrote it, "" when a person did.
	SenderSessionID string `json:"sender_session_id,omitempty"`
}

// A position identifies a message only within one revision. Changing the
// order, editing a message and starting delivery all invalidate old positions.
type MessageQueue struct {
	Revision int64           `json:"revision"`
	Paused   bool            `json:"paused"`
	Problem  string          `json:"problem,omitempty"`
	Messages []QueuedMessage `json:"messages"`
}

var ErrQueueChanged = errors.New("the queue changed, review it before trying again")

func (s *Store) MessageQueue(id string) (MessageQueue, error) {
	var queue MessageQueue
	var messages []byte
	err := s.dbRO.QueryRow("SELECT revision,paused,problem,messages FROM session_message_queues WHERE session_id=$1", id).Scan(&queue.Revision, &queue.Paused, &queue.Problem, &messages)
	if errors.Is(err, sql.ErrNoRows) {
		return MessageQueue{Messages: []QueuedMessage{}}, nil
	}
	if err != nil {
		return queue, err
	}
	err = json.Unmarshal(messages, &queue.Messages)
	return queue, err
}

func (s *Store) SaveMessageQueue(id string, queue *MessageQueue) error {
	data, err := json.Marshal(queue.Messages)
	if err != nil {
		return err
	}
	var revision int64
	err = s.db.QueryRow(`INSERT INTO session_message_queues AS q (session_id,revision,paused,problem,messages)
 VALUES ($1,1,$2,$3,$4)
 ON CONFLICT (session_id) DO UPDATE SET revision=q.revision+1,paused=excluded.paused,problem=excluded.problem,messages=excluded.messages
 WHERE q.revision=$5 RETURNING revision`, id, queue.Paused, queue.Problem, string(data), queue.Revision).Scan(&revision)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrQueueChanged
	}
	if err != nil {
		return err
	}
	queue.Revision = revision
	return nil
}
