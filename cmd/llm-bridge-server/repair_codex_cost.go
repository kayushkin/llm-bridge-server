package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"strconv"

	"github.com/kayushkin/llm-bridge-server/internal/agents/modelpricing"
	"github.com/kayushkin/llm-bridge/msg"
)

// Older wrappers sent a provider or an empty string. Only repair a single
// session whose model and repeated notifications were checked in its rollout.
type codexRepair struct {
	sessionID string
	model     string
	repeats   map[int64]bool
	apply     bool
}

func repairCodexCostCommand(args []string) {
	flags := flag.NewFlagSet("repair-codex-cost", flag.ExitOnError)
	request := codexRepair{repeats: make(map[int64]bool)}
	flags.StringVar(&request.sessionID, "session", "", "one Codex session ID")
	flags.StringVar(&request.model, "model", "", "model ID verified for every turn")
	flags.BoolVar(&request.apply, "apply", false, "commit the repair of an inactive session")
	flags.Func("repeat", "event ID of a verified repeat of the preceding call", func(value string) error {
		id, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return err
		}
		request.repeats[id] = true
		return nil
	})
	if err := flags.Parse(args); err != nil {
		log.Fatal(err)
	}
	if request.sessionID == "" || request.model == "" || flags.NArg() != 0 {
		flags.Usage()
		log.Fatal("supply a session and a verified model")
	}
	db, err := sql.Open("pgx", importPostgresURL())
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	total, err := request.run(db)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%s %s estimated $%.6f (applied=%t)\n", request.sessionID, request.model, total, request.apply)
}

func (request codexRepair) run(db *sql.DB) (float64, error) {
	tx, err := db.BeginTx(context.Background(), &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var input, output float64
	var provider string
	var calls int
	err = tx.QueryRow(`SELECT m.input_cost,m.output_cost,m.provider,(s.api_spend_detail::jsonb->>'calls')::int
 FROM bridge_core.sessions s JOIN models.models m ON m.id=s.harness_config::jsonb->>'model'
 WHERE s.bridge_id=$1 AND s.harness='codex' AND m.id=$2 AND s.spend_usd=0
 AND s.max_budget_usd=0 AND (NOT $3 OR (s.pid=0 AND s.state IN ('idle','completed','aborted','error','awaiting_user')))
 FOR UPDATE OF s`, request.sessionID, request.model, request.apply).Scan(&input, &output, &provider, &calls)
	if err != nil {
		return 0, fmt.Errorf("need a matching unpriced Codex session without a budget, stopped before applying: %w", err)
	}
	prices, err := request.priceHistory(tx, provider, input, output)
	if err != nil {
		return 0, err
	}
	if len(prices) != calls || calls == 0 || prices[calls-1] <= 0 {
		return 0, fmt.Errorf("cannot reconcile %d stored calls with %d estimates", calls, len(prices))
	}
	total := prices[calls-1]
	if !request.apply {
		return total, nil
	}
	if err := request.writeTotals(tx, prices); err != nil {
		return 0, err
	}
	return total, tx.Commit()
}

// A repeat has to match the preceding call and be named explicitly. Equal
// counts alone do not establish that two notifications describe one call.
func (request codexRepair) priceHistory(tx *sql.Tx, provider string, input, output float64) ([]float64, error) {
	rows, err := tx.Query(`SELECT id,data->'api_call' FROM session_log.events WHERE session_id=$1 AND type='api_call' ORDER BY id`, request.sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var prices []float64
	var previous msg.APICallEvent
	var running float64
	repeats := 0
	for rows.Next() {
		var id int64
		var data []byte
		if err := rows.Scan(&id, &data); err != nil {
			return nil, err
		}
		var call msg.APICallEvent
		if err := json.Unmarshal(data, &call); err != nil {
			return nil, err
		}
		if call.CostUSD != 0 || call.QuerySource != "" || (call.Model != "" && call.Model != provider && call.Model != request.model) {
			return nil, fmt.Errorf("unexpected priced call, source or model at event %d", id)
		}
		call.Model = request.model
		if request.repeats[id] {
			if len(prices) == 0 || call != previous {
				return nil, fmt.Errorf("event %d does not repeat the previous call", id)
			}
			repeats++
		} else {
			cost, known := modelpricing.CodexCallUSD(&call, input, output)
			if !known {
				return nil, fmt.Errorf("event %d ran at service tier %q, whose price nobody recorded", id, call.ServiceTier)
			}
			running += cost
		}
		prices = append(prices, running)
		previous = call
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if repeats != len(request.repeats) {
		return nil, errors.New("not every repeat belongs to this session")
	}
	return prices, nil
}

// Only the derived dollar figures and model labels change. Preserve every
// raw call, result, token count and timestamp. Rebuild cached turns on read.
func (request codexRepair) writeTotals(tx *sql.Tx, prices []float64) error {
	result, err := tx.Exec(`WITH numbered AS (
 SELECT id,type,row_number() OVER(PARTITION BY type ORDER BY id) AS n,
        count(*) OVER(PARTITION BY type) AS entries
 FROM session_log.events WHERE session_id=$1 AND type IN ('api_spend_total','session_cost')
 ), priced AS (SELECT id,type,($3::float8[])[n] AS usd FROM numbered WHERE entries=cardinality($3::float8[]))
 UPDATE session_log.events e SET data=CASE p.type
 WHEN 'api_spend_total' THEN jsonb_set(e.data::jsonb,'{api_spend_total}',(e.data->'api_spend_total')::jsonb ||
 jsonb_build_object('total_usd',p.usd,'by_model',jsonb_build_object($2::text,p.usd)))
 ELSE jsonb_set(e.data::jsonb,'{session_cost}',(e.data->'session_cost')::jsonb ||
 jsonb_build_object('total_usd',p.usd,'api_spend_usd',p.usd)) END
 FROM priced p WHERE e.id=p.id AND COALESCE((e.data->p.type->>'total_usd')::float8,-1)=0`, request.sessionID, request.model, prices)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 2*int64(len(prices)) {
		return errors.New("incomplete cost history")
	}
	_, err = tx.Exec(`UPDATE session_log.session_usage_by_hour h SET session_cost_total_usd=a.usd
 FROM (SELECT floor(extract(epoch FROM created_at)/3600)*3600 AS hour_start, max((data->'session_cost'->>'total_usd')::float8) AS usd FROM session_log.events
 WHERE session_id=$1 AND type='session_cost' GROUP BY 1) a WHERE h.session_id=$1 AND h.hour_start_unix=a.hour_start`, request.sessionID)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE session_log.turns SET materializer_version=0 WHERE session_id=$1`, request.sessionID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE session_log.sessions SET model=$2 WHERE session_id=$1`, request.sessionID, request.model); err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE bridge_core.sessions SET spend_usd=$3,api_spend_detail=(api_spend_detail::jsonb ||
 jsonb_build_object('api_spend_usd',$3::float8,'by_model',jsonb_build_object($2::text,$3::float8)))::text WHERE bridge_id=$1`, request.sessionID, request.model, prices[len(prices)-1])
	return err
}
