package store

// harness_program_versions keeps, for each harness, what its updater last
// saw (internal/automation/backgroundwork/harnesstasks). The migration says
// what a row holds.

import (
	"fmt"
	"time"
)

// HarnessProgramVersions is one row of harness_program_versions.
type HarnessProgramVersions struct {
	Harness string `json:"harness"`
	// InstalledVersion is what the program's --version said after the run,
	// or "" when it could not be read.
	InstalledVersion string `json:"installed_version"`
	// NewestVersion is the newest release the run saw.
	NewestVersion string    `json:"newest_version"`
	CheckedAt     time.Time `json:"checked_at"`
}

// RecordHarnessProgramVersions replaces the harness's row with what one run
// of its updater saw.
func (s *Store) RecordHarnessProgramVersions(versions HarnessProgramVersions) error {
	if versions.Harness == "" || versions.NewestVersion == "" || versions.CheckedAt.IsZero() {
		return fmt.Errorf("record harness program versions: harness, newest version and time are all required, got %+v", versions)
	}
	if _, err := s.db.Exec(`INSERT INTO harness_program_versions (harness, installed_version, newest_version, checked_at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (harness) DO UPDATE SET installed_version = excluded.installed_version, newest_version = excluded.newest_version, checked_at = excluded.checked_at`,
		versions.Harness, versions.InstalledVersion, versions.NewestVersion, versions.CheckedAt.UTC()); err != nil {
		return fmt.Errorf("record the versions the %s updater saw: %w", versions.Harness, err)
	}
	return nil
}

// HarnessProgramVersionsByHarness answers every harness's row, by harness.
func (s *Store) HarnessProgramVersionsByHarness() (map[string]HarnessProgramVersions, error) {
	rows, err := s.db.Query(`SELECT harness, installed_version, newest_version, checked_at FROM harness_program_versions`)
	if err != nil {
		return nil, fmt.Errorf("read the versions the harness updaters saw: %w", err)
	}
	defer rows.Close()
	byHarness := map[string]HarnessProgramVersions{}
	for rows.Next() {
		var versions HarnessProgramVersions
		if err := rows.Scan(&versions.Harness, &versions.InstalledVersion, &versions.NewestVersion, &versions.CheckedAt); err != nil {
			return nil, fmt.Errorf("read the versions the harness updaters saw: %w", err)
		}
		byHarness[versions.Harness] = versions
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the versions the harness updaters saw: %w", err)
	}
	return byHarness, nil
}
