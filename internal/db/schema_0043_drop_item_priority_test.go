package db

import (
	"strings"
	"testing"
)

// Item priority was removed: upgrading a database that holds items drops the
// column and keeps every row, its other values, its indexes and its search entry.
func TestMigrationDropsItemPriorityAndKeepsRows(t *testing.T) {
	raw := openFixtureAtVersion(t, 42)
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := raw.Exec(stmt, args...); err != nil {
			t.Fatalf("fixture insert failed: %v\n%s", err, stmt)
		}
	}
	exec(`INSERT INTO items (id, key, type, root_id, title, brief, acceptance_json, status, priority, revision, created_at, updated_at)
		VALUES ('itm_1', 'EPIC-1', 'epic', 'itm_1', 'Urgent epic', 'quarterly invoicing', '["ships"]', 'in_progress', 0, 7, 100, 200)`)
	exec(`INSERT INTO items (id, key, type, parent_id, root_id, title, status, priority, sort_order, created_at, updated_at)
		VALUES ('itm_2', 'STORY-1', 'story', 'itm_1', 'itm_1', 'Child story', 'ready', 3, 4, 300, 400)`)
	exec(`INSERT INTO agents (id, name, kind, model, role, item_id, root_item_id, brief, state, created_at)
		VALUES ('agt_1', 'agent-one', 'claude', 'm', 'orchestrator', 'itm_1', 'itm_1', 'b', 'active', 0)`)
	before := namedRowSnapshot(t, raw, `SELECT * FROM items ORDER BY id`)
	beforeIndexes := indexList(t, raw, "items")

	continueMigrating(t, raw, 42)

	after := namedRowSnapshot(t, raw, `SELECT * FROM items ORDER BY id`)
	if len(after) != len(before) {
		t.Fatalf("items rows = %d after upgrading, want %d", len(after), len(before))
	}
	for i, row := range before {
		if v, ok := after[i]["priority"]; ok {
			t.Fatalf("%s still has a priority column (value %s)", row["key"], v)
		}
		for col, want := range row {
			if col == "priority" {
				continue
			}
			if got := after[i][col]; got != want {
				t.Errorf("%s.%s = %q after upgrading, want %q", row["key"], col, got, want)
			}
		}
	}
	if got := indexList(t, raw, "items"); len(got) != len(beforeIndexes) {
		t.Errorf("items indexes = %v, want %v", got, beforeIndexes)
	}
	var found string
	if err := raw.QueryRow(`SELECT i.key FROM items_fts f JOIN items i ON i.rowid = f.rowid
		WHERE items_fts MATCH 'invoicing'`).Scan(&found); err != nil || found != "EPIC-1" {
		t.Errorf("search after upgrading = %q, %v; want EPIC-1", found, err)
	}
	if n := foreignKeyCheckViolations(t, raw); n != 0 {
		t.Errorf("foreign_key_check reported %d violation(s)", n)
	}
	// The column is gone from the schema itself, not only from SELECT *.
	if _, err := raw.Exec(`UPDATE items SET priority = 1`); err == nil || !strings.Contains(err.Error(), "priority") {
		t.Errorf("writing items.priority = %v, want no such column", err)
	}
}
