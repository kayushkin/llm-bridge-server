package orchestratorstore

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/kayushkin/llm-bridge-server/postgresstorage"
	"github.com/kayushkin/llm-bridge/msg"
)

// MachineBusySpell is one stretch of a machine being busy. The machine watch
// keeps one per machine until the machine has been calm a while, so the home
// session hears of a busy machine once and not at every look.
type MachineBusySpell struct {
	ID          string `json:"id"`
	MachineID   string `json:"machine_id"`
	MachineName string `json:"machine_name"`
	// Resource and Because are what the machine ran short of when it was last
	// seen busy.
	Resource   msg.MachineResource `json:"resource"`
	Because    string              `json:"because"`
	StartedAt  time.Time           `json:"started_at"`
	LastBusyAt time.Time           `json:"last_busy_at"`
	// EndedAt is zero while the spell lasts, and then when the machine was
	// last busy.
	EndedAt time.Time `json:"ended_at,omitzero"`
	// RaisedAt is when the home session was told, in RaisedMessageID;
	// NotRaisedBecause is why it has not been, at the latest look.
	RaisedAt         time.Time `json:"raised_at,omitzero"`
	RaisedMessageID  string    `json:"raised_message_id,omitempty"`
	NotRaisedBecause string    `json:"not_raised_because,omitempty"`
}

// BusyMachine is one machine a look found busy.
type BusyMachine struct {
	MachineID   string
	MachineName string
	Busy        msg.MachineBusy
}

const machineBusySpellColumns = `seq, machine_id, machine_name, resource, because, started_at, last_busy_at, ended_at, raised_at, raised_message_id, not_raised_because`

func scanMachineBusySpell(row interface{ Scan(...any) error }) (MachineBusySpell, error) {
	var spell MachineBusySpell
	var sequence int64
	var endedAt, raisedAt sql.NullTime
	if err := row.Scan(&sequence, &spell.MachineID, &spell.MachineName, &spell.Resource, &spell.Because, &spell.StartedAt, &spell.LastBusyAt,
		&endedAt, &raisedAt, &spell.RaisedMessageID, &spell.NotRaisedBecause); err != nil {
		return MachineBusySpell{}, err
	}
	spell.ID = postgresstorage.FormatRecordID("machine_busy_spell", sequence)
	spell.EndedAt, spell.RaisedAt = timeOf(endedAt), timeOf(raisedAt)
	return spell, nil
}

// RecordBusyMachines records one look at the machines: it ends the spell of
// every machine last busy calmFor ago or longer, carries on or begins the
// spell of each busy machine, and answers those, in the order given.
func (s *Store) RecordBusyMachines(ctx context.Context, busy []BusyMachine, calmFor time.Duration, now time.Time) ([]MachineBusySpell, error) {
	spells := make([]MachineBusySpell, 0, len(busy))
	err := s.inLockedTransaction(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE machine_busy_spells SET ended_at = last_busy_at WHERE ended_at IS NULL AND last_busy_at <= $1`, now.Add(-calmFor)); err != nil {
			return fmt.Errorf("orchestrator: ending the busy spells that are over: %w", err)
		}
		for _, machine := range busy {
			spell, err := scanMachineBusySpell(tx.QueryRowContext(ctx, `
				INSERT INTO machine_busy_spells (machine_id, machine_name, resource, because, started_at, last_busy_at)
				VALUES ($1, $2, $3, $4, $5, $5)
				ON CONFLICT (machine_id) WHERE ended_at IS NULL DO UPDATE
				SET machine_name = excluded.machine_name, resource = excluded.resource, because = excluded.because, last_busy_at = excluded.last_busy_at
				RETURNING `+machineBusySpellColumns, machine.MachineID, machine.MachineName, machine.Busy.Resource, machine.Busy.Because, now))
			if err != nil {
				return fmt.Errorf("orchestrator: recording that machine %s is busy: %w", machine.MachineID, err)
			}
			spells = append(spells, spell)
		}
		return nil
	})
	return spells, err
}

// MarkMachineBusySpellRaised records that the home session was told of the
// spell, in messageID.
func (s *Store) MarkMachineBusySpellRaised(ctx context.Context, id, messageID string, now time.Time) error {
	return s.updateMachineBusySpell(ctx, id, `UPDATE machine_busy_spells SET raised_at = $2, raised_message_id = $3, not_raised_because = '' WHERE seq = $1`, now, messageID)
}

// NoteMachineBusySpellNotRaised records why the home session was not told of
// the spell at this look.
func (s *Store) NoteMachineBusySpellNotRaised(ctx context.Context, id, because string) error {
	return s.updateMachineBusySpell(ctx, id, `UPDATE machine_busy_spells SET not_raised_because = $2 WHERE seq = $1`, because)
}

func (s *Store) updateMachineBusySpell(ctx context.Context, id, update string, values ...any) error {
	sequence, err := postgresstorage.ParseRecordID("machine_busy_spell", id)
	if err != nil {
		return err
	}
	result, err := s.db.ExecContext(ctx, update, append([]any{sequence}, values...)...)
	if err != nil {
		return fmt.Errorf("orchestrator: updating %s: %w", id, err)
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("orchestrator: updating %s: %w", id, err)
	}
	if updated != 1 {
		return fmt.Errorf("orchestrator: updating %s changed %d rows, not 1", id, updated)
	}
	return nil
}

// MachineBusySpells answers the newest spells, newest first.
func (s *Store) MachineBusySpells(ctx context.Context, limit int) ([]MachineBusySpell, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+machineBusySpellColumns+` FROM machine_busy_spells ORDER BY seq DESC LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("orchestrator: reading the busy spells: %w", err)
	}
	defer rows.Close()
	spells := []MachineBusySpell{}
	for rows.Next() {
		spell, err := scanMachineBusySpell(rows)
		if err != nil {
			return nil, fmt.Errorf("orchestrator: reading the busy spells: %w", err)
		}
		spells = append(spells, spell)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("orchestrator: reading the busy spells: %w", err)
	}
	return spells, nil
}
