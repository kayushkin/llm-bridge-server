package store

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

// machine_stats_samples keeps every reading of every machine's health, one
// row per machine per minute, for the Machines page's history. Rows older
// than the retention are deleted by the sampler (internal/server).

// machineStatsTimeFormat is fixed-width so times compare as text in SQL.
const machineStatsTimeFormat = "2006-01-02T15:04:05.000000000Z"

// RecordMachineStatsSample stores one reading of a machine. A second reading
// with the same time replaces the first.
func (s *Store) RecordMachineStatsSample(machineID string, stats msg.MachineStats) error {
	if machineID == "" {
		return fmt.Errorf("record machine stats: no machine id")
	}
	if stats.CollectedAt.IsZero() {
		return fmt.Errorf("record machine stats for %s: no collection time", machineID)
	}
	encoded, err := json.Marshal(stats)
	if err != nil {
		return fmt.Errorf("encode machine stats: %w", err)
	}
	_, err = s.db.Exec(`
		INSERT INTO machine_stats_samples (machine_id, collected_at, stats_json) VALUES ($1, $2, $3)
		ON CONFLICT(machine_id, collected_at) DO UPDATE SET stats_json = excluded.stats_json`,
		machineID, stats.CollectedAt.UTC().Format(machineStatsTimeFormat), string(encoded))
	return err
}

// LatestMachineStats returns each machine's newest reading, keyed by machine id.
//
// It steps along the primary key from one machine to the next and reads one row for
// each. Grouping the table by machine read every reading of every machine, 150,000 of
// them, to answer with five.
func (s *Store) LatestMachineStats() (map[string]msg.MachineStats, error) {
	rows, err := s.db.Query(`
		WITH RECURSIVE machine AS (
			(SELECT machine_id FROM machine_stats_samples ORDER BY machine_id LIMIT 1)
			UNION ALL
			SELECT (SELECT samples.machine_id FROM machine_stats_samples AS samples
				WHERE samples.machine_id > machine.machine_id
				ORDER BY samples.machine_id LIMIT 1)
			FROM machine WHERE machine.machine_id IS NOT NULL
		)
		SELECT machine.machine_id, newest.stats_json
		FROM machine CROSS JOIN LATERAL (
			SELECT samples.stats_json FROM machine_stats_samples AS samples
			WHERE samples.machine_id = machine.machine_id
			ORDER BY samples.collected_at DESC LIMIT 1
		) AS newest`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	latest := map[string]msg.MachineStats{}
	for rows.Next() {
		var machineID, encoded string
		if err := rows.Scan(&machineID, &encoded); err != nil {
			return nil, err
		}
		var stats msg.MachineStats
		if err := json.Unmarshal([]byte(encoded), &stats); err != nil {
			return nil, fmt.Errorf("decode machine stats for %s: %w", machineID, err)
		}
		latest[machineID] = stats
	}
	return latest, rows.Err()
}

// MachineStatsSamplesBetween returns a machine's readings collected in
// [since, until), oldest first.
func (s *Store) MachineStatsSamplesBetween(machineID string, since, until time.Time) ([]msg.MachineStats, error) {
	rows, err := s.db.Query(`
		SELECT stats_json FROM machine_stats_samples
		WHERE machine_id = $1 AND collected_at >= $2 AND collected_at < $3
		ORDER BY collected_at`,
		machineID, since.UTC().Format(machineStatsTimeFormat), until.UTC().Format(machineStatsTimeFormat))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var samples []msg.MachineStats
	for rows.Next() {
		var encoded string
		if err := rows.Scan(&encoded); err != nil {
			return nil, err
		}
		var stats msg.MachineStats
		if err := json.Unmarshal([]byte(encoded), &stats); err != nil {
			return nil, fmt.Errorf("decode machine stats for %s: %w", machineID, err)
		}
		samples = append(samples, stats)
	}
	return samples, rows.Err()
}

// DeleteMachineStatsSamplesBefore deletes readings collected before cutoff
// and returns how many it deleted.
func (s *Store) DeleteMachineStatsSamplesBefore(cutoff time.Time) (int64, error) {
	result, err := s.db.Exec(`DELETE FROM machine_stats_samples WHERE collected_at < $1`, cutoff.UTC().Format(machineStatsTimeFormat))
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}
