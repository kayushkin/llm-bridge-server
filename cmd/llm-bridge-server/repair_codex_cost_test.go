package main

import (
	"github.com/kayushkin/llm-bridge-server/internal/agents/models"
	logstore "github.com/kayushkin/llm-bridge-server/internal/sessionlog/store"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
	"testing"
)

func TestRepairCodexCost(t *testing.T) {
	core, err := store.Module()
	if err != nil {
		t.Fatal(err)
	}
	events, err := logstore.Module()
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := models.Module()
	if err != nil {
		t.Fatal(err)
	}
	db := postgrestest.NewDatabase(t, core, events, catalog).OpenAsAdministrator()
	_, err = db.Exec(`
 INSERT INTO models.providers (id,name) VALUES ('provider','Example');
 INSERT INTO models.models (id,provider,name,input_cost,output_cost) VALUES ('sample','provider','Sample',2,10);
 INSERT INTO bridge_core.sessions (bridge_id,harness,state,harness_config,api_spend_detail) VALUES ('chat','codex','idle','{"model":"sample"}','{"calls":2}');
 INSERT INTO session_log.sessions(session_id,model) VALUES('chat','provider');
 INSERT INTO session_log.session_usage_by_hour(session_id,hour_start_unix) VALUES('chat',0);
 INSERT INTO session_log.events(id,session_id,type,data,created_at)
 SELECT id,'chat',kind,body::json,to_timestamp(id) FROM (VALUES
 (1,'api_call','{"api_call":{"model":"provider","input_tokens":100000,"cache_read_tokens":500000,"output_tokens":20000}}'),
 (2,'api_spend_total','{"api_spend_total":{"total_usd":0,"calls":1}}'),
 (3,'session_cost','{"session_cost":{"total_usd":0}}'),
 (4,'api_call','{"api_call":{"model":"","input_tokens":100000,"cache_read_tokens":500000,"output_tokens":20000}}'),
 (5,'api_spend_total','{"api_spend_total":{"total_usd":0,"calls":2}}'),
 (6,'session_cost','{"session_cost":{"total_usd":0}}')) AS fixture(id,kind,body)`)
	if err != nil {
		t.Fatal(err)
	}
	repair := codexRepair{sessionID: "chat", model: "sample", repeats: map[int64]bool{4: true}}
	if total, err := repair.run(db); err != nil || total != 0.5 {
		t.Fatalf("preview %v %v", total, err)
	}
	repair.apply = true
	if total, err := repair.run(db); err != nil || total != 0.5 {
		t.Fatalf("apply %v %v", total, err)
	}
	if _, err := repair.run(db); err == nil {
		t.Fatal("reapplied a repair")
	}
	var correct bool
	err = db.QueryRow(`SELECT s.spend_usd=0.5 AND s.api_spend_detail::jsonb->'by_model'->>'sample'='0.5'
 AND h.session_cost_total_usd=0.5 AND l.model='sample'
 AND (SELECT data->'api_spend_total'->'by_model'->>'sample' FROM session_log.events WHERE id=5)='0.5'
 AND (SELECT data->'api_call'->>'model' FROM session_log.events WHERE id=1)='provider'
 FROM bridge_core.sessions s JOIN session_log.sessions l ON s.bridge_id=l.session_id JOIN session_log.session_usage_by_hour h ON h.session_id=l.session_id
 WHERE s.bridge_id='chat'`).Scan(&correct)
	if err != nil || !correct {
		t.Fatalf("repaired figures disagree: %v", err)
	}
}
