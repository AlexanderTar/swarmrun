package db

import (
	"reflect"
	"testing"
)

// 0038 adds the assistant grant tables and widens requests.responded_via, which
// rebuilds requests. Everything already stored must survive that rebuild.
func TestMigration0038AddsAssistantTables(t *testing.T) {
	raw := openFixtureAtVersion(t, 37)
	continueMigratingTo(t, raw, 37, 38)
	for _, table := range []string{"assistant_clients", "assistant_grants", "assistant_tokens", "oauth_codes"} {
		var n int
		if err := raw.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Fatalf("table %s missing after 0038", table)
		}
	}
}

func TestMigration0038AllowsAssistantRespondedViaAndKeepsRequests(t *testing.T) {
	raw := openFixtureAtVersion(t, 37)
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := raw.Exec(stmt, args...); err != nil {
			t.Fatalf("fixture insert failed: %v\n%s", err, stmt)
		}
	}
	exec(`INSERT INTO items (id, key, type, root_id, title, status, created_at, updated_at)
		VALUES ('itm_1', 'SPIKE-1', 'spike', 'itm_1', 'test spike', 'in_progress', 0, 0)`)
	exec(`INSERT INTO agents (id, name, kind, model, role, item_id, root_item_id, brief, state, created_at)
		VALUES ('agt_1', 'agent-one', 'claude', 'm', 'orchestrator', 'itm_1', 'itm_1', 'b', 'active', 0)`)
	exec(`INSERT INTO sessions (id, agent_id, attempt, generation, token_hash, tmux_name, cwd, state, cwd_kind, started_at)
		VALUES ('ses_1', 'agt_1', 1, 1, 'tok', 'tm', '/tmp', 'running', 'neutral', 0)`)
	exec(`INSERT INTO requests (id, kind, agent_id, session_id, item_id, prompt, options_json, state, responded_via, binding_json, created_at)
		VALUES ('req_1', 'approve_plan', 'agt_1', 'ses_1', 'itm_1', 'a stored summary', '["Approve"]', 'approved', 'board', '{"ref":"req_1"}', 5)`)
	exec(`INSERT INTO notifications (id, level, kind, title, body, agent_id, item_id, request_id, dedup_key, created_at)
		VALUES ('ntf_1', 'action', 'request.approve_plan', 't', 'b', 'agt_1', 'itm_1', 'req_1', 'dk_1', 7)`)

	insertVia := `INSERT INTO requests (id, kind, item_id, prompt, state, responded_via, created_at)
		VALUES ('req_2', 'approve_plan', 'itm_1', 'p', 'approved', ?, 0)`
	if _, err := raw.Exec(insertVia, "assistant"); err == nil {
		t.Fatal("responded_via = 'assistant' must be refused before 0038")
	}
	before := namedRowSnapshot(t, raw, `SELECT * FROM requests ORDER BY id`)
	beforeFK := foreignKeyList(t, raw, "requests")

	continueMigratingTo(t, raw, 37, 38)

	if !reflect.DeepEqual(before, namedRowSnapshot(t, raw, `SELECT * FROM requests ORDER BY id`)) {
		t.Fatal("requests rows changed by the rebuild")
	}
	if diff := cmpFKLists(beforeFK, foreignKeyList(t, raw, "requests")); diff != "" {
		t.Fatalf("requests foreign keys changed: %s", diff)
	}
	if _, err := raw.Exec(insertVia, "assistant"); err != nil {
		t.Fatalf("responded_via = 'assistant' refused after 0038: %v", err)
	}
	for _, v := range []string{"menubar", "board", "cli", "terminal", "auto"} {
		if _, err := raw.Exec(`INSERT INTO requests (id, kind, item_id, prompt, state, responded_via, created_at)
			VALUES ('req_' || ?, 'approve_plan', 'itm_1', 'p', 'approved', ?, 0)`, v, v); err != nil {
			t.Fatalf("existing responded_via %q refused after 0038: %v", v, err)
		}
	}
	// a fresh id, so only the CHECK on responded_via can refuse this row
	if _, err := raw.Exec(`INSERT INTO requests (id, kind, item_id, prompt, state, responded_via, created_at)
		VALUES ('req_bogus', 'approve_plan', 'itm_1', 'p', 'approved', 'bogus', 0)`); err == nil {
		t.Fatal("an unrelated responded_via value must still be refused")
	}
	var open int
	if err := raw.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name IN ('requests_open', 'requests_hitl_open')`).Scan(&open); err != nil || open != 2 {
		t.Fatalf("requests indexes after rebuild = %d, %v; want 2", open, err)
	}
	var ntfReq string
	if err := raw.QueryRow(`SELECT request_id FROM notifications WHERE id = 'ntf_1'`).Scan(&ntfReq); err != nil || ntfReq != "req_1" {
		t.Fatalf("notification lost its request: %q, %v", ntfReq, err)
	}
	if n := foreignKeyCheckViolations(t, raw); n != 0 {
		t.Fatalf("foreign_key_check reported %d violation(s)", n)
	}
}
