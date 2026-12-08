package db

import (
	"database/sql"
	"path"
	"reflect"
	"strings"
	"testing"
)

// requestKindsMigration is the file that adds the item-less request kinds. Tests
// locate it by name, not by position, so migrations other packages add before it
// never move the fixture.
const requestKindsMigration = "0042_request_kinds.sql"

func migrationIndex(t *testing.T, name string) int {
	t.Helper()
	files, err := migrationFiles()
	if err != nil {
		t.Fatal(err)
	}
	for i, f := range files {
		if path.Base(f) == name {
			return i
		}
	}
	t.Fatalf("migration %s not found", name)
	return -1
}

var requestKindsBefore = []string{"question", "prompt", "blocker", "confirm_repos", "approve_section",
	"approve_plan", "approve_report", "accept_epic", "accept_fix", "close_spike"}

func seedRequestKindsFixture(t *testing.T, raw *sql.DB) {
	t.Helper()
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
	for i, k := range requestKindsBefore {
		exec(`INSERT INTO requests (id, kind, agent_id, session_id, item_id, prompt, options_json, state, responded_via, binding_json, response_text, created_at)
			VALUES (?, ?, 'agt_1', 'ses_1', 'itm_1', ?, '["Approve"]', 'approved', 'board', '{"ref":"x"}', 'ok', ?)`,
			"req_"+k, k, "prompt of "+k, i+1)
	}
	exec(`INSERT INTO notifications (id, level, kind, title, body, agent_id, item_id, request_id, dedup_key, created_at)
		VALUES ('ntf_1', 'action', 'request.approve_plan', 't', 'b', 'agt_1', 'itm_1', 'req_approve_plan', 'dk_1', 7)`)
}

func TestMigrationRequestKindsKeepsEveryRowOfEveryKind(t *testing.T) {
	idx := migrationIndex(t, requestKindsMigration)
	raw := openFixtureAtVersion(t, idx)
	seedRequestKindsFixture(t, raw)
	before := namedRowSnapshot(t, raw, `SELECT * FROM requests ORDER BY id`)
	beforeFK := foreignKeyList(t, raw, "requests")
	if len(before) != len(requestKindsBefore) {
		t.Fatalf("fixture holds %d requests, want %d", len(before), len(requestKindsBefore))
	}

	continueMigratingTo(t, raw, idx, idx+1)

	if !reflect.DeepEqual(before, namedRowSnapshot(t, raw, `SELECT * FROM requests ORDER BY id`)) {
		t.Fatal("requests rows changed by the rebuild")
	}
	if diff := cmpFKLists(beforeFK, foreignKeyList(t, raw, "requests")); diff != "" {
		t.Fatalf("requests foreign keys changed: %s", diff)
	}
	var open int
	if err := raw.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name IN ('requests_open', 'requests_hitl_open')`).Scan(&open); err != nil || open != 2 {
		t.Fatalf("requests indexes after rebuild = %d, %v; want 2", open, err)
	}
	var ntfReq string
	if err := raw.QueryRow(`SELECT request_id FROM notifications WHERE id = 'ntf_1'`).Scan(&ntfReq); err != nil || ntfReq != "req_approve_plan" {
		t.Fatalf("notification lost its request: %q, %v", ntfReq, err)
	}
	if n := foreignKeyCheckViolations(t, raw); n != 0 {
		t.Fatalf("foreign_key_check reported %d violation(s)", n)
	}
}

func TestMigrationRequestKindsAllowsItemlessKindsOnly(t *testing.T) {
	idx := migrationIndex(t, requestKindsMigration)
	raw := openFixtureAtVersion(t, idx)
	seedRequestKindsFixture(t, raw)
	insert := func(id, kind string, item any) error {
		_, err := raw.Exec(`INSERT INTO requests (id, kind, item_id, prompt, state, created_at)
			VALUES (?, ?, ?, 'p', 'open', 0)`, id, kind, item)
		return err
	}
	for _, k := range []string{"swarm_update", "mcp_share"} {
		if err := insert("pre_"+k, k, "itm_1"); err == nil {
			t.Fatalf("kind %s must be refused before the migration", k)
		}
	}

	continueMigratingTo(t, raw, idx, idx+1)

	for _, k := range []string{"swarm_update", "mcp_share"} {
		if err := insert("none_"+k, k, nil); err != nil {
			t.Fatalf("%s with no item refused: %v", k, err)
		}
		if err := insert("item_"+k, k, "itm_1"); err != nil {
			t.Fatalf("%s with an item refused: %v", k, err)
		}
	}
	for _, k := range requestKindsBefore {
		if err := insert("noitem_"+k, k, nil); err == nil {
			t.Fatalf("kind %s with no item must still be refused", k)
		} else if !strings.Contains(err.Error(), "constraint") {
			t.Fatalf("kind %s with no item: unexpected error %v", k, err)
		}
		if err := insert("withitem_"+k, k, "itm_1"); err != nil {
			t.Fatalf("kind %s with an item refused: %v", k, err)
		}
	}
	if err := insert("bogus", "bogus_kind", nil); err == nil {
		t.Fatal("an unknown kind must still be refused")
	}
}
