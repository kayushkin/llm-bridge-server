package store

// harness_model_lists keeps, for each harness, the models and efforts its own
// program last said it offers. The migration says what a row holds.

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

// RecordHarnessModelList replaces what the harness's program last said it
// offers. An empty list is refused: it would empty every picker.
func (s *Store) RecordHarnessModelList(list msg.HarnessModelList) error {
	if list.Harness == "" || list.ProgramVersion == "" || len(list.Models) == 0 || list.ReadAt == nil {
		return fmt.Errorf("record a harness's model list: harness, program version, models and time are all required, got %+v", list)
	}
	models, err := json.Marshal(list.Models)
	if err != nil {
		return fmt.Errorf("record the model list of %s: %w", list.Harness, err)
	}
	if _, err := s.db.Exec(`INSERT INTO harness_model_lists (harness, program_version, models, read_at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (harness) DO UPDATE SET program_version = excluded.program_version, models = excluded.models, read_at = excluded.read_at`,
		string(list.Harness), list.ProgramVersion, string(models), list.ReadAt.UTC()); err != nil {
		return fmt.Errorf("record the model list of %s: %w", list.Harness, err)
	}
	return nil
}

// HarnessModelLists answers every harness's list, by harness.
func (s *Store) HarnessModelLists() (map[msg.Harness]msg.HarnessModelList, error) {
	rows, err := s.db.Query(`SELECT harness, program_version, models, read_at FROM harness_model_lists`)
	if err != nil {
		return nil, fmt.Errorf("read the harnesses' model lists: %w", err)
	}
	defer rows.Close()
	lists := map[msg.Harness]msg.HarnessModelList{}
	for rows.Next() {
		var list msg.HarnessModelList
		var models []byte
		var readAt time.Time
		if err := rows.Scan(&list.Harness, &list.ProgramVersion, &models, &readAt); err != nil {
			return nil, fmt.Errorf("read the harnesses' model lists: %w", err)
		}
		if err := json.Unmarshal(models, &list.Models); err != nil {
			return nil, fmt.Errorf("read the model list of %s: %w", list.Harness, err)
		}
		readAt = readAt.UTC()
		list.ReadAt = &readAt
		lists[list.Harness] = list
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the harnesses' model lists: %w", err)
	}
	return lists, nil
}
