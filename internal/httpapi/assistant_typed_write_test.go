package httpapi

import (
	"strings"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/items"
)

func itemByKey(t *testing.T, e *runtimeEnv, key string) items.Item {
	t.Helper()
	it, err := e.items.Get(bg, key)
	if err != nil {
		t.Fatalf("item %s: %v", key, err)
	}
	return it
}

func TestItemCreateMakesADraftUnlessAskedOtherwise(t *testing.T) {
	e := assistantRuntimeEnv(t)
	_, tok := grantWith(t, e.env, "read", "write")
	out := callTool(t, e.env, tok, "swarm_item_create", map[string]any{
		"type": "chore", "title": "Reply to the invoice mail", "brief": "From the 3 Dec email.", "acceptance": []string{"Replied"}})
	if out.IsError {
		t.Fatalf("create = %+v", out)
	}
	key, _ := out.Meta["key"].(string)
	it := itemByKey(t, e, key)
	if it.Status != items.Draft || it.Title != "Reply to the invoice mail" || it.Brief != "From the 3 Dec email." || len(it.Acceptance) != 1 {
		t.Errorf("created item = %+v, want a Draft chore with the brief and acceptance", it)
	}
	// a parent places the new item in a tree
	out = callTool(t, e.env, tok, "swarm_item_create", map[string]any{"type": "story", "title": "Under the epic", "parent": e.Seed.RootKey})
	if out.IsError || itemByKey(t, e, out.Meta["key"].(string)).ParentKey != e.Seed.RootKey {
		t.Errorf("create with parent = %+v", out)
	}
	// status ready is the one other start
	out = callTool(t, e.env, tok, "swarm_item_create", map[string]any{"type": "chore", "title": "Ready one", "status": "ready"})
	if out.IsError || itemByKey(t, e, out.Meta["key"].(string)).Status != items.Ready {
		t.Errorf("create ready = %+v", out)
	}
}

func TestItemCreateIsRefusedWithoutWriteAndForSpikes(t *testing.T) {
	e := assistantRuntimeEnv(t)
	_, readOnly := grantWith(t, e.env, "read")
	_, writer := grantWith(t, e.env, "read", "write")
	if out := callTool(t, e.env, readOnly, "swarm_item_create", map[string]any{"type": "chore", "title": "Sneaky"}); !out.IsError || !strings.Contains(out.Text, "write") {
		t.Errorf("read-only create = %+v, want an error naming write", out)
	}
	if _, body := e.api("GET", "/api/items?q=Sneaky", nil); strings.Contains(string(body), "Sneaky") {
		t.Errorf("the refused create still wrote an item")
	}
	// a spike starts an agent, so it is not a plain create
	if out := callTool(t, e.env, writer, "swarm_item_create", map[string]any{"type": "spike", "title": "Look into it"}); !out.IsError {
		t.Errorf("create spike = %+v, want an error", out)
	}
	if out := callTool(t, e.env, writer, "swarm_item_create", map[string]any{"type": "chore", "title": "Bad status", "status": "done"}); !out.IsError {
		t.Errorf("create as done = %+v, want an error", out)
	}
}

func TestItemUpdateEditsWithinScopeAndChecksTheRevision(t *testing.T) {
	e := assistantRuntimeEnv(t)
	_, writer := grantWith(t, e.env, "read", "write")
	it, err := e.items.Create(bg, items.CreateInput{Type: items.Chore, Title: "Before"}, items.User("board"))
	if err != nil {
		t.Fatal(err)
	}
	out := callTool(t, e.env, writer, "swarm_item_update", map[string]any{"key": it.Key, "revision": it.Revision, "title": "After", "brief": "New brief"})
	if out.IsError {
		t.Fatalf("update = %+v", out)
	}
	got := itemByKey(t, e, it.Key)
	if got.Title != "After" || got.Brief != "New brief" || got.Revision != it.Revision+1 {
		t.Errorf("updated item = %+v", got)
	}
	// the old revision is stale now
	if out := callTool(t, e.env, writer, "swarm_item_update", map[string]any{"key": it.Key, "revision": it.Revision, "title": "Stale"}); !out.IsError {
		t.Errorf("stale update = %+v, want an error", out)
	}
	// promote Draft to Ready is write; closing as done needs approve
	if out := callTool(t, e.env, writer, "swarm_item_update", map[string]any{"key": it.Key, "revision": got.Revision, "status": "ready"}); out.IsError {
		t.Errorf("promote = %+v", out)
	}
	ready := itemByKey(t, e, it.Key)
	if out := callTool(t, e.env, writer, "swarm_item_update", map[string]any{"key": it.Key, "revision": ready.Revision, "status": "done"}); !out.IsError || !strings.Contains(out.Text, "approve") {
		t.Errorf("close without approve = %+v, want an error naming approve", out)
	}
	if itemByKey(t, e, it.Key).Status != items.Ready {
		t.Errorf("the refused close changed the status")
	}
}

func TestItemStartNeedsControlAndStartsAnOrchestrator(t *testing.T) {
	e := assistantRuntimeEnv(t)
	_, writer := grantWith(t, e.env, "read", "write")
	_, controller := grantWith(t, e.env, "read", "write", "control")
	epic, err := e.items.Create(bg, items.CreateInput{Type: items.Epic, Title: "Start me"}, items.User("board"))
	if err != nil {
		t.Fatal(err)
	}
	if out := callTool(t, e.env, writer, "swarm_item_start", map[string]any{"key": epic.Key}); !out.IsError || !strings.Contains(out.Text, "control") {
		t.Errorf("start without control = %+v, want an error naming control", out)
	}
	var n int
	e.s.DB.QueryRowContext(bg, `SELECT COUNT(*) FROM agents WHERE item_id = ?`, epic.ID).Scan(&n)
	if n != 0 {
		t.Fatalf("the refused start made %d agents", n)
	}
	out := callTool(t, e.env, controller, "swarm_item_start", map[string]any{"key": epic.Key})
	if out.IsError {
		t.Fatalf("start = %+v", out)
	}
	e.s.DB.QueryRowContext(bg, `SELECT COUNT(*) FROM agents WHERE item_id = ? AND role = 'orchestrator'`, epic.ID).Scan(&n)
	if n != 1 {
		t.Errorf("start made %d orchestrators, want 1", n)
	}
}

// Item priority was removed: neither a typed tool nor swarm_api accepts it, and no row carries it.
func TestAssistantRefusesAndOmitsPriority(t *testing.T) {
	e := assistantRuntimeEnv(t)
	_, writer := grantWith(t, e.env, "read", "write")
	it, err := e.items.Create(bg, items.CreateInput{Type: items.Chore, Title: "Before"}, items.User("board"))
	if err != nil {
		t.Fatal(err)
	}
	out := callTool(t, e.env, writer, "swarm_items_list", map[string]any{"q": "Before"})
	rows, _ := out.Meta["items"].([]any)
	if len(rows) != 1 {
		t.Fatalf("list = %+v, want the chore", out)
	}
	if row := rows[0].(map[string]any); row["key"] != it.Key {
		t.Errorf("row = %v", row)
	} else if v, ok := row["priority"]; ok {
		t.Errorf("a listed row still carries priority %v", v)
	}
	for tool, args := range map[string]map[string]any{
		"swarm_item_create": {"type": "chore", "title": "Sneaky", "priority": 1},
		"swarm_item_update": {"key": it.Key, "revision": it.Revision, "title": "After", "priority": nil},
	} {
		if out := callTool(t, e.env, writer, tool, args); !out.IsError || !strings.Contains(out.Text, items.ErrPriorityRemoved.Message) {
			t.Errorf("%s with priority = %+v, want an error naming the removal", tool, out)
		}
	}
	for _, c := range []struct {
		method, path string
		body         map[string]any
	}{
		{"POST", "/api/items", map[string]any{"type": "chore", "title": "Sneaky", "priority": 1}},
		{"PATCH", "/api/items/" + it.Key, map[string]any{"revision": it.Revision, "priority": 1}},
	} {
		_, status, body := apiCall(t, e.env, writer, c.method, c.path, map[string]any{"body": c.body})
		if status != 400 || !strings.Contains(body, items.ErrPriorityRemoved.Message) {
			t.Errorf("swarm_api %s with priority = %d %s, want 400 naming the removal", c.method, status, body)
		}
	}
	if got := itemByKey(t, e, it.Key); got.Title != "Before" || got.Revision != it.Revision {
		t.Errorf("a refused edit changed the item: %+v", got)
	}
	out = callTool(t, e.env, writer, "swarm_items_list", map[string]any{"q": "Sneaky"})
	if rows, _ := out.Meta["items"].([]any); out.IsError || len(rows) != 0 {
		t.Errorf("a refused create still wrote an item: %+v", out)
	}
}
