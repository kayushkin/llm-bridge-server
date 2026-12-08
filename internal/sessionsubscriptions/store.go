package sessionsubscriptions

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/incomingmessages"
)

// store is the module's tables.
type store struct {
	db *sql.DB
}

const subscriptionColumns = `id, session_id, message_kind, conditions, note, maximum_deliveries, deliveries, failed_attempts,
	checked_through, created_by, created_at, expires_at, ended_at, end_reason, end_detail`

func scanSubscription(row interface{ Scan(...any) error }) (Subscription, error) {
	var subscription Subscription
	var conditions []byte
	var endedAt sql.NullTime
	var endReason sql.NullString
	err := row.Scan(&subscription.ID, &subscription.SessionID, &subscription.MessageKind, &conditions, &subscription.Note,
		&subscription.MaximumDeliveries, &subscription.Deliveries, &subscription.FailedAttempts, &subscription.CheckedThrough,
		&subscription.CreatedBy, &subscription.CreatedAt, &subscription.ExpiresAt, &endedAt, &endReason, &subscription.EndDetail)
	if err != nil {
		return Subscription{}, err
	}
	if err := json.Unmarshal(conditions, &subscription.Conditions); err != nil {
		return Subscription{}, fmt.Errorf("the conditions of %s: %w", subscription.ID, err)
	}
	if endedAt.Valid {
		subscription.EndedAt = &endedAt.Time
		subscription.EndReason = EndReason(endReason.String)
	}
	return subscription, nil
}

func scanSubscriptions(rows *sql.Rows, err error) ([]Subscription, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	subscriptions := []Subscription{}
	for rows.Next() {
		subscription, err := scanSubscription(rows)
		if err != nil {
			return nil, err
		}
		subscriptions = append(subscriptions, subscription)
	}
	return subscriptions, rows.Err()
}

func (store store) create(ctx context.Context, subscription Subscription) (Subscription, error) {
	conditions, err := json.Marshal(subscription.Conditions)
	if err != nil {
		return Subscription{}, err
	}
	return scanSubscription(store.db.QueryRowContext(ctx, `
		INSERT INTO subscriptions (session_id, message_kind, conditions, note, maximum_deliveries, checked_through, created_by, created_at, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING `+subscriptionColumns,
		subscription.SessionID, subscription.MessageKind, conditions, subscription.Note, subscription.MaximumDeliveries,
		subscription.CheckedThrough, subscription.CreatedBy, subscription.CreatedAt, subscription.ExpiresAt))
}

func (store store) countOpen(ctx context.Context, sessionID string) (int, error) {
	var open int
	err := store.db.QueryRowContext(ctx, `SELECT count(*) FROM subscriptions WHERE session_id = $1 AND ended_at IS NULL`, sessionID).Scan(&open)
	return open, err
}

// listForSession answers the session's newest 100 subscriptions, newest first.
func (store store) listForSession(ctx context.Context, sessionID string) ([]Subscription, error) {
	return scanSubscriptions(store.db.QueryContext(ctx,
		`SELECT `+subscriptionColumns+` FROM subscriptions WHERE session_id = $1 ORDER BY seq DESC LIMIT 100`, sessionID))
}

func (store store) get(ctx context.Context, sessionID, subscriptionID string) (Subscription, error) {
	subscription, err := scanSubscription(store.db.QueryRowContext(ctx,
		`SELECT `+subscriptionColumns+` FROM subscriptions WHERE session_id = $1 AND id = $2`, sessionID, subscriptionID))
	if errors.Is(err, sql.ErrNoRows) {
		return Subscription{}, ErrNotFound
	}
	return subscription, err
}

// listOpen answers every open subscription, oldest first.
func (store store) listOpen(ctx context.Context) ([]Subscription, error) {
	return scanSubscriptions(store.db.QueryContext(ctx,
		`SELECT `+subscriptionColumns+` FROM subscriptions WHERE ended_at IS NULL ORDER BY seq`))
}

// advance moves an open subscription's position forward to checkedThrough.
func (store store) advance(ctx context.Context, subscriptionID string, checkedThrough int64) error {
	_, err := store.db.ExecContext(ctx, `UPDATE subscriptions SET checked_through = $2
		WHERE id = $1 AND ended_at IS NULL AND checked_through < $2`, subscriptionID, checkedThrough)
	return err
}

// recordDelivery records that the message at position was sent, moves the
// position to it, and ends the subscription once it has sent its maximum. It
// answers the subscription as it stands after.
func (store store) recordDelivery(ctx context.Context, subscriptionID string, position int64, deliveredAt time.Time, held bool) (Subscription, error) {
	transaction, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return Subscription{}, err
	}
	defer transaction.Rollback()
	inserted, err := transaction.ExecContext(ctx, `INSERT INTO deliveries (subscription_id, position, delivered_at, held)
		VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING`, subscriptionID, position, deliveredAt, held)
	if err != nil {
		return Subscription{}, err
	}
	count, err := inserted.RowsAffected()
	if err != nil {
		return Subscription{}, fmt.Errorf("record the delivery to %s: %w", subscriptionID, err)
	}
	if count == 0 {
		return Subscription{}, fmt.Errorf("the delivery of position %d to %s was recorded before", position, subscriptionID)
	}
	subscription, err := scanSubscription(transaction.QueryRowContext(ctx, `
		UPDATE subscriptions SET deliveries = deliveries + 1, failed_attempts = 0, checked_through = GREATEST(checked_through, $2),
			ended_at = CASE WHEN deliveries + 1 >= maximum_deliveries THEN $3::timestamptz END,
			end_reason = CASE WHEN deliveries + 1 >= maximum_deliveries THEN $4::text END
		WHERE id = $1 AND ended_at IS NULL
		RETURNING `+subscriptionColumns, subscriptionID, position, deliveredAt, string(EndDeliveredAll)))
	if err != nil {
		return Subscription{}, fmt.Errorf("record the delivery to %s: %w", subscriptionID, err)
	}
	return subscription, transaction.Commit()
}

// recordFailedAttempt counts a send that failed for a reason that may pass,
// and answers how many have failed in a row.
func (store store) recordFailedAttempt(ctx context.Context, subscriptionID string) (int, error) {
	var attempts int
	err := store.db.QueryRowContext(ctx, `UPDATE subscriptions SET failed_attempts = failed_attempts + 1
		WHERE id = $1 RETURNING failed_attempts`, subscriptionID).Scan(&attempts)
	return attempts, err
}

// end ends an open subscription, and reports whether this call ended it.
func (store store) end(ctx context.Context, subscriptionID string, reason EndReason, detail string, endedAt time.Time) (bool, error) {
	result, err := store.db.ExecContext(ctx, `UPDATE subscriptions SET ended_at = $2, end_reason = $3, end_detail = $4
		WHERE id = $1 AND ended_at IS NULL`, subscriptionID, endedAt, string(reason), detail)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

func (store store) followsJob(ctx context.Context, jobID int64) (bool, error) {
	var follows bool
	err := store.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM subscriptions
		WHERE ended_at IS NULL AND message_kind = $1
		AND conditions @> jsonb_build_array(jsonb_build_object('field', 'job_id', 'equals', $2::bigint)))`,
		incomingmessages.SchedulerRunFinishedKind, jobID).Scan(&follows)
	return follows, err
}
