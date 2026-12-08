package store

import (
	"encoding/json"
	"fmt"

	"github.com/kayushkin/llm-bridge/msg"
)

// machine_repository_copies keeps each machine's latest reading of its
// repositories folder (package repositorycopies), one row per machine.

// RecordMachineRepositoryCopies keeps report as the machine's latest,
// replacing the one before.
func (s *Store) RecordMachineRepositoryCopies(machineID string, report msg.RepositoryCopiesReport) error {
	if machineID == "" {
		return fmt.Errorf("record repository copies: no machine id")
	}
	if report.ReadAt.IsZero() {
		return fmt.Errorf("record repository copies of %s: no read time", machineID)
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		return fmt.Errorf("encode the repository copies of %s: %w", machineID, err)
	}
	if _, err := s.db.Exec(`INSERT INTO machine_repository_copies (machine_id, read_at, report_json) VALUES ($1, $2, $3)
		ON CONFLICT (machine_id) DO UPDATE SET read_at = EXCLUDED.read_at, report_json = EXCLUDED.report_json`,
		machineID, report.ReadAt.UTC(), string(encoded)); err != nil {
		return fmt.Errorf("record the repository copies of %s: %w", machineID, err)
	}
	return nil
}

// LatestMachineRepositoryCopies returns every machine's latest report, keyed
// by machine id.
func (s *Store) LatestMachineRepositoryCopies() (map[string]msg.RepositoryCopiesReport, error) {
	rows, err := s.dbRO.Query(`SELECT machine_id, report_json FROM machine_repository_copies`)
	if err != nil {
		return nil, fmt.Errorf("read repository copies: %w", err)
	}
	defer rows.Close()
	reports := map[string]msg.RepositoryCopiesReport{}
	for rows.Next() {
		var machineID, encoded string
		if err := rows.Scan(&machineID, &encoded); err != nil {
			return nil, fmt.Errorf("read repository copies: %w", err)
		}
		var report msg.RepositoryCopiesReport
		if err := json.Unmarshal([]byte(encoded), &report); err != nil {
			return nil, fmt.Errorf("decode the repository copies of %s: %w", machineID, err)
		}
		reports[machineID] = report
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read repository copies: %w", err)
	}
	return reports, nil
}
