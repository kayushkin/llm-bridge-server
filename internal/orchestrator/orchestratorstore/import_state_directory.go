package orchestratorstore

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/postgresstorage"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/standalonesqlite"
)

// moduleTables are every table of the module, which an import must find
// empty.
var moduleTables = []string{
	"state", "session_states", "home_session", "sweep_sessions_before_code", "remarks", "leftovers", "leftover_sessions",
	"sweep_receipts", "input_readings", "home_session_delivery", "context_part_versions", "one_shot_runs", "one_shot_conversation",
}

// standaloneState is the state file the standalone orchestratord kept,
// state.json, field for field.
type standaloneState struct {
	SessionState map[string]string `json:"session_state"`
	SweptAt      time.Time         `json:"swept_at"`
	Settings     Settings          `json:"settings"`
	Week         struct {
		Start                      time.Time `json:"start"`
		SpentOutsideHomeSessionUSD float64   `json:"spent_outside_home_session_usd"`
	} `json:"week"`
	HomeSession        *HomeSession             `json:"home_session"`
	Sweeps             []SweepSessionBeforeCode `json:"sweeps"`
	Remarks            []Remark                 `json:"remarks"`
	NextRemarkNumber   int64                    `json:"next_remark_number"`
	Leftovers          []Leftover               `json:"leftovers"`
	NextLeftoverNumber int64                    `json:"next_leftover_number"`
	SweepReceipts      []SweepReceipt           `json:"sweep_receipts"`
}

// standaloneConversationMessage is one line of convo.jsonl.
type standaloneConversationMessage struct {
	ID      string    `json:"id"`
	Role    string    `json:"role"`
	Content string    `json:"content"`
	Tokens  int       `json:"tokens"`
	At      time.Time `json:"at"`
}

// standaloneContextPartVersion is one line of a context/<part>.jsonl file.
type standaloneContextPartVersion struct {
	ID              string    `json:"id"`
	Part            string    `json:"part"`
	Title           string    `json:"title"`
	Timestamp       time.Time `json:"timestamp"`
	Content         string    `json:"content"`
	Tokens          int       `json:"tokens"`
	RanOrchestrator bool      `json:"ran_orchestrator"`
	Note            string    `json:"note"`
}

// ImportCounts says what an import copied.
type ImportCounts struct {
	SessionStates           int            `json:"session_states"`
	HomeSessionID           string         `json:"home_session_id"`
	SweepSessionsBeforeCode int            `json:"sweep_sessions_before_code"`
	Remarks                 int            `json:"remarks"`
	Leftovers               int            `json:"leftovers"`
	SweepReceipts           int            `json:"sweep_receipts"`
	InputReadings           int            `json:"input_readings"`
	Delivered               bool           `json:"delivered"`
	ContextPartVersions     map[string]int `json:"context_part_versions"`
	OneShotRuns             int            `json:"one_shot_runs"`
	OneShotConversation     int            `json:"one_shot_conversation"`
}

// ImportStateDirectory copies the state directory of a standalone
// orchestratord into the module behind db, as it is: switches, week, sweep
// cursor, home session, sweep sessions, remarks and leftovers with their ids,
// receipts, input board, the delivery cursor, every version of every context
// part, and the one-shot runs and their conversation. It runs in one
// transaction, so it copies everything or nothing. It refuses a module that
// already holds a row, a field it does not know (data it would drop), and an
// id that does not have the form its record's numbering gives; afterwards new
// remarks and leftovers number on from the highest the standalone store had
// handed out. The changelog and the home session's directory are files the
// orchestrator keeps where they are, and are not copied.
func ImportStateDirectory(ctx context.Context, db *sql.DB, directory string) (ImportCounts, error) {
	counts := ImportCounts{ContextPartVersions: map[string]int{}}
	var state standaloneState
	if err := decodeFileStrictly(filepath.Join(directory, "state.json"), &state); err != nil {
		return counts, err
	}
	var readings []InputReading
	if err := decodeFileStrictly(filepath.Join(directory, "input-health.json"), &readings); err != nil {
		return counts, err
	}
	var delivered *Delivered
	if err := decodeFileStrictly(filepath.Join(directory, "home-session-delivered.json"), &delivered); err != nil && !errors.Is(err, os.ErrNotExist) {
		return counts, err
	}
	contextFiles, err := filepath.Glob(filepath.Join(directory, "context", "*.jsonl"))
	if err != nil {
		return counts, err
	}
	slices.Sort(contextFiles)
	err = postgresstorage.InTransaction(ctx, db, func(tx *sql.Tx) error {
		if err := standalonesqlite.RefuseRowsInModule(ctx, tx, ModuleSchema, moduleTables...); err != nil {
			return err
		}
		if err := importState(ctx, tx, state, &counts); err != nil {
			return err
		}
		for _, reading := range readings {
			if err := writeInputReading(ctx, tx, reading); err != nil {
				return err
			}
		}
		counts.InputReadings = len(readings)
		if delivered != nil {
			if err := writeDelivered(ctx, tx, *delivered); err != nil {
				return err
			}
			counts.Delivered = true
		}
		for _, path := range contextFiles {
			part := strings.TrimSuffix(filepath.Base(path), ".jsonl")
			copied, err := importContextPartFile(ctx, tx, path, part)
			if err != nil {
				return err
			}
			counts.ContextPartVersions[part] = copied
		}
		if counts.OneShotRuns, err = importJSONLines(filepath.Join(directory, "runs.jsonl"), func(run OneShotRun) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO one_shot_runs (`+oneShotRunColumns+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)`,
				run.ID, run.At, run.Trigger, run.Model, run.ModelRole, run.Message, run.Reply, run.InjectedTokens, run.InputTokens, run.OutputTokens,
				run.CacheReadTokens, run.CacheCreateTokens, run.CostUSD, run.DurationMS, run.Pinged, run.Error)
			return err
		}); err != nil {
			return err
		}
		if counts.OneShotConversation, err = importJSONLines(filepath.Join(directory, "convo.jsonl"), func(message standaloneConversationMessage) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO one_shot_conversation (message_id, role, content, tokens, at) VALUES ($1, $2, $3, $4, $5)`,
				message.ID, message.Role, message.Content, message.Tokens, message.At)
			return err
		}); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return ImportCounts{}, fmt.Errorf("importing the orchestrator state directory %s: %w", directory, err)
	}
	return counts, nil
}

func importState(ctx context.Context, tx *sql.Tx, state standaloneState, counts *ImportCounts) error {
	if state.Week.Start.IsZero() || state.SweptAt.IsZero() {
		return fmt.Errorf("state.json has no week start or no swept_at")
	}
	if state.Settings.WeekLimitUSD < 0 {
		return fmt.Errorf("state.json's week_limit_usd %v is below zero", state.Settings.WeekLimitUSD)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO state (autonomous_mode_enabled, week_limit_usd, week_start, spent_outside_home_session_usd, swept_at) VALUES ($1, $2, $3, $4, $5)`,
		state.Settings.Enabled, state.Settings.WeekLimitUSD, state.Week.Start, state.Week.SpentOutsideHomeSessionUSD, state.SweptAt); err != nil {
		return fmt.Errorf("copying the state: %w", err)
	}
	if err := insertSessionStates(ctx, tx, state.SessionState); err != nil {
		return err
	}
	counts.SessionStates = len(state.SessionState)
	if home := state.HomeSession; home != nil {
		if _, err := tx.ExecContext(ctx, `INSERT INTO home_session (session_id, created_at, replaced_session_id, spend_at_week_start_usd, last_spend_usd, last_spend_read_at) VALUES ($1, $2, $3, $4, $5, $6)`,
			home.SessionID, home.CreatedAt, home.ReplacedSessionID, home.SpendAtWeekStartUSD, home.LastSpendUSD, nullTime(home.LastSpendReadAt)); err != nil {
			return fmt.Errorf("copying the home session: %w", err)
		}
		counts.HomeSessionID = home.SessionID
	}
	for _, sweep := range state.Sweeps {
		if _, err := tx.ExecContext(ctx, `INSERT INTO sweep_sessions_before_code (session_id, created_at, last_spend_usd, last_spend_read_at, report, reported_at) VALUES ($1, $2, $3, $4, $5, $6)`,
			sweep.SessionID, sweep.CreatedAt, sweep.LastSpendUSD, nullTime(sweep.LastSpendReadAt), sweep.Report, nullTime(sweep.ReportedAt)); err != nil {
			return fmt.Errorf("copying sweep session %s: %w", sweep.SessionID, err)
		}
	}
	counts.SweepSessionsBeforeCode = len(state.Sweeps)
	if err := importRemarks(ctx, tx, state.Remarks, state.NextRemarkNumber); err != nil {
		return err
	}
	counts.Remarks = len(state.Remarks)
	if err := importLeftovers(ctx, tx, state.Leftovers, state.NextLeftoverNumber); err != nil {
		return err
	}
	counts.Leftovers = len(state.Leftovers)
	if err := importSweepReceipts(ctx, tx, state.SweepReceipts); err != nil {
		return err
	}
	counts.SweepReceipts = len(state.SweepReceipts)
	return nil
}

// importRemarks copies the remarks with their ids, and numbers new ones on
// from the highest of theirs and nextNumber.
func importRemarks(ctx context.Context, tx *sql.Tx, remarks []Remark, nextNumber int64) error {
	lastRemark := nextNumber
	for _, remark := range remarks {
		sequence, err := postgresstorage.ParseRecordID("remark", remark.ID)
		if err != nil {
			return err
		}
		lastRemark = max(lastRemark, sequence)
		if _, err := tx.ExecContext(ctx, `INSERT INTO remarks (seq, session_id, text, created_at, closed_at, closed_because) VALUES ($1, $2, $3, $4, $5, $6)`,
			sequence, remark.SessionID, remark.Text, remark.CreatedAt, nullTime(remark.ClosedAt), remark.ClosedBecause); err != nil {
			return fmt.Errorf("copying %s: %w", remark.ID, err)
		}
	}
	return postgresstorage.ContinueNumberingAfter(ctx, tx, "remarks", "seq", lastRemark)
}

// importLeftovers copies the leftovers with their ids and the sessions that
// left each, and numbers new ones on from the highest of theirs and
// nextNumber.
func importLeftovers(ctx context.Context, tx *sql.Tx, leftovers []Leftover, nextNumber int64) error {
	lastLeftover := nextNumber
	for _, leftover := range leftovers {
		sequence, err := postgresstorage.ParseRecordID("leftover", leftover.ID)
		if err != nil {
			return err
		}
		lastLeftover = max(lastLeftover, sequence)
		if _, err := tx.ExecContext(ctx, `INSERT INTO leftovers (seq, key, kind, repo_path, repo_store_id, branch, worktree, text, first_seen_at, last_seen_at, state, raised_at, dismissed_at, dismissed_because, cleared_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)`,
			sequence, leftover.Key, leftover.Kind, leftover.RepoPath, leftover.RepoStoreID, leftover.Branch, leftover.Worktree, leftover.Text, leftover.FirstSeenAt, leftover.LastSeenAt,
			leftover.State, nullTime(leftover.RaisedAt), nullTime(leftover.DismissedAt), leftover.DismissedBecause, nullTime(leftover.ClearedAt)); err != nil {
			return fmt.Errorf("copying %s: %w", leftover.ID, err)
		}
		for position, sessionID := range leftover.LeftBySessionIDs {
			if err := addLeftoverSession(ctx, tx, sequence, position, sessionID); err != nil {
				return err
			}
		}
	}
	return postgresstorage.ContinueNumberingAfter(ctx, tx, "leftovers", "seq", lastLeftover)
}

// importSweepReceipts copies the receipts of the sweeps.
func importSweepReceipts(ctx context.Context, tx *sql.Tx, receipts []SweepReceipt) error {
	for _, receipt := range receipts {
		encoded, err := json.Marshal(receipt)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO sweep_receipts (at, receipt) VALUES ($1, $2)`, receipt.At, encoded); err != nil {
			return fmt.Errorf("copying the receipt of the sweep at %s: %w", receipt.At, err)
		}
	}
	return nil
}

func importContextPartFile(ctx context.Context, tx *sql.Tx, path, part string) (int, error) {
	return importJSONLines(path, func(version standaloneContextPartVersion) error {
		if version.Part != part {
			return fmt.Errorf("version %s names part %q in the file of %q", version.ID, version.Part, part)
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO context_part_versions (`+contextPartVersionColumns+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			version.ID, version.Part, version.Title, version.Timestamp, version.Content, version.Tokens, version.RanOrchestrator, version.Note)
		return err
	})
}

// importJSONLines decodes each line of a JSON Lines file strictly and hands it
// to insert, in order, and answers how many it handed over. A missing file is
// none.
func importJSONLines[Line any](path string, insert func(Line) error) (int, error) {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer file.Close()
	reader := bufio.NewReaderSize(file, 1<<20)
	copied := 0
	for lineNumber := 1; ; lineNumber++ {
		line, err := reader.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var decoded Line
			if err := decodeStrictly(line, &decoded); err != nil {
				return copied, fmt.Errorf("%s line %d: %w", path, lineNumber, err)
			}
			if err := insert(decoded); err != nil {
				return copied, fmt.Errorf("%s line %d: %w", path, lineNumber, err)
			}
			copied++
		}
		if errors.Is(err, io.EOF) {
			return copied, nil
		}
		if err != nil {
			return copied, fmt.Errorf("reading %s: %w", path, err)
		}
	}
}

func decodeFileStrictly(path string, into any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := decodeStrictly(data, into); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// decodeStrictly decodes one JSON value and refuses a field the type does not
// have, so an import never drops data it did not expect.
func decodeStrictly(data []byte, into any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return err
	}
	if decoder.More() {
		return fmt.Errorf("more than one JSON value")
	}
	return nil
}
