package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/db"
	"github.com/AlexanderTar/swarmrun/internal/ids"
	"github.com/AlexanderTar/swarmrun/internal/items"
)

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// assistantRuntimeEnv is the seeded runtime tree behind the tunnel with a login,
// so typed assistant tools see agents, requests and checkpoints.
func assistantRuntimeEnv(t *testing.T) *runtimeEnv {
	t.Helper()
	withOwnIPs(t, "192.168.1.20")
	e, _ := newRuntimeServerWith(t, behindTheTunnel)
	return e
}

// behindTheTunnel gives a server a tunnel and a login, so /assistant/mcp answers.
func behindTheTunnel(d *Deps) {
	d.Tunnel = &fakeTunnel{st: TunnelStatus{Enabled: true, State: "connected", URL: "wss://r.example", PublicURL: tunnelPublic}}
	d.HasCredentials = func(context.Context) bool { return true }
}

type listedRow struct {
	Key          string `json:"key"`
	Type         string `json:"type"`
	Title        string `json:"title"`
	Status       string `json:"status"`
	Priority     int    `json:"priority"`
	UpdatedAt    int64  `json:"updated_at"`
	OpenRequests int    `json:"open_requests"`
}

type listedPage struct {
	Items      []listedRow `json:"items"`
	NextCursor string      `json:"next_cursor"`
}

func listItemsTool(t *testing.T, e *env, token string, args map[string]any) (toolOut, listedPage) {
	t.Helper()
	out := callTool(t, e, token, "swarm_items_list", args)
	var page listedPage
	if !out.IsError {
		page = decode[listedPage](t, mustJSON(t, out.Meta))
	}
	return out, page
}

func keysOf(rows []listedRow) []string {
	var keys []string
	for _, r := range rows {
		keys = append(keys, r.Key)
	}
	return keys
}

func TestItemsListPagesOpenTopLevelItemsWithACursor(t *testing.T) {
	e := assistantRuntimeEnv(t)
	_, tok := grantWith(t, e.env, "read")
	var want []string
	for i := range 5 {
		it, err := e.items.Create(bg, items.CreateInput{Type: items.Chore, Title: fmt.Sprintf("Chore %d", i)}, items.User("board"))
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, it.Key)
	}
	done, err := e.items.Create(bg, items.CreateInput{Type: items.Chore, Title: "Already finished"}, items.User("board"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.DB.ExecContext(bg, `UPDATE items SET status = 'done' WHERE id = ?`, done.ID); err != nil {
		t.Fatal(err)
	}
	// the seeded tree's epic is open and top-level; its story and task are not top-level
	want = append(want, e.Seed.RootKey, e.Seed.SpikeKey)

	var got []string
	cursor := ""
	pages := 0
	for {
		args := map[string]any{"limit": 3}
		if cursor != "" {
			args["cursor"] = cursor
		}
		out, page := listItemsTool(t, e.env, tok, args)
		if out.IsError {
			t.Fatalf("list page %d = %+v", pages, out)
		}
		if len(page.Items) > 3 {
			t.Fatalf("page %d holds %d rows, limit was 3", pages, len(page.Items))
		}
		got = append(got, keysOf(page.Items)...)
		pages++
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
		if pages > 10 {
			t.Fatal("the cursor never ends")
		}
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("paged keys = %v, want exactly the open top-level items %v", got, want)
	}
	if pages != 3 {
		t.Errorf("%d pages for 7 rows at limit 3, want 3", pages)
	}
}

func TestItemsListRowsAreCompact(t *testing.T) {
	e := assistantRuntimeEnv(t)
	_, tok := grantWith(t, e.env, "read")
	if _, err := e.items.Create(bg, items.CreateInput{Type: items.Chore, Title: "Tidy", Brief: strings.Repeat("long brief ", 200)}, items.User("board")); err != nil {
		t.Fatal(err)
	}
	// an open request on the seeded epic shows as a count on its row
	agentID, itemID := agentIDByName(t, e, e.Seed.AgentName), itemIDByKey(t, e, e.Seed.RootKey)
	if _, err := e.s.DB.ExecContext(bg, `INSERT INTO requests (id, kind, agent_id, item_id, prompt, options_json, state, created_at)
		VALUES (?, 'question', ?, ?, 'Keep it?', '[]', 'open', ?)`, ids.New("req"), agentID, itemID, db.Millis(time.Now())); err != nil {
		t.Fatal(err)
	}
	out, page := listItemsTool(t, e.env, tok, nil)
	if out.IsError {
		t.Fatalf("list = %+v", out)
	}
	if strings.Contains(out.Text, "long brief") {
		t.Errorf("a list row carries the brief: %.200s", out.Text)
	}
	byKey := map[string]listedRow{}
	for _, r := range page.Items {
		byKey[r.Key] = r
	}
	epic := byKey[e.Seed.RootKey]
	if epic.Title != "Root epic" || epic.Type != "epic" || epic.Status == "" || epic.UpdatedAt == 0 || epic.OpenRequests != 1 {
		t.Errorf("epic row = %+v, want its title, type, status, updated_at and one open request", epic)
	}
}

func TestItemsListFiltersAndTheCursorStaysInsideThem(t *testing.T) {
	e := assistantRuntimeEnv(t)
	_, tok := grantWith(t, e.env, "read")
	for i := range 3 {
		if _, err := e.items.Create(bg, items.CreateInput{Type: items.Bug, Title: fmt.Sprintf("Crash %d", i)}, items.User("board")); err != nil {
			t.Fatal(err)
		}
	}
	out, page := listItemsTool(t, e.env, tok, map[string]any{"type": "bug", "limit": 2})
	if out.IsError || len(page.Items) != 2 || page.NextCursor == "" {
		t.Fatalf("first bug page = %+v %+v", out, page)
	}
	_, next := listItemsTool(t, e.env, tok, map[string]any{"type": "bug", "limit": 2, "cursor": page.NextCursor})
	if len(next.Items) != 1 || next.NextCursor != "" {
		t.Errorf("second bug page = %+v, want the last bug and no cursor", next)
	}
	for _, r := range append(page.Items, next.Items...) {
		if r.Type != "bug" {
			t.Errorf("type=bug returned %+v", r)
		}
	}
	_, found := listItemsTool(t, e.env, tok, map[string]any{"q": "Root epic"})
	if !slices.Equal(keysOf(found.Items), []string{e.Seed.RootKey}) {
		t.Errorf("q=Root epic = %v, want only the epic", keysOf(found.Items))
	}
	// a status filter replaces the open default, so a finished item can be found
	if _, err := e.s.DB.ExecContext(bg, `UPDATE items SET status = 'done' WHERE key = ?`, e.Seed.SpikeKey); err != nil {
		t.Fatal(err)
	}
	_, doneList := listItemsTool(t, e.env, tok, map[string]any{"status": "done"})
	if !slices.Equal(keysOf(doneList.Items), []string{e.Seed.SpikeKey}) {
		t.Errorf("status=done = %v, want the finished spike", keysOf(doneList.Items))
	}
	// root lists the whole tree, children included
	_, tree := listItemsTool(t, e.env, tok, map[string]any{"root": e.Seed.RootKey})
	for _, k := range []string{e.Seed.RootKey, e.Seed.StoryKey, e.Seed.TaskKey} {
		if !slices.Contains(keysOf(tree.Items), k) {
			t.Errorf("root=%s misses %s: %v", e.Seed.RootKey, k, keysOf(tree.Items))
		}
	}
	if out, _ := listItemsTool(t, e.env, tok, map[string]any{"cursor": "not-a-cursor"}); !out.IsError {
		t.Errorf("a made-up cursor = %+v, want an error", out)
	}
}

func TestItemsListLimitDefaultsTo50AndIsCappedAt200(t *testing.T) {
	e := assistantRuntimeEnv(t)
	_, tok := grantWith(t, e.env, "read")
	for i := range 210 {
		if _, err := e.items.Create(bg, items.CreateInput{Type: items.Chore, Title: fmt.Sprintf("Bulk %d", i)}, items.User("board")); err != nil {
			t.Fatal(err)
		}
	}
	_, def := listItemsTool(t, e.env, tok, nil)
	if len(def.Items) != 50 || def.NextCursor == "" {
		t.Errorf("default page = %d rows, cursor %q; want 50 and a cursor", len(def.Items), def.NextCursor)
	}
	_, big := listItemsTool(t, e.env, tok, map[string]any{"limit": 100000})
	if len(big.Items) != 200 || big.NextCursor == "" {
		t.Errorf("limit 100000 = %d rows, cursor %q; want 200 and a cursor", len(big.Items), big.NextCursor)
	}
}

func TestItemGetReturnsTheItemItsChildrenAgentsAndRequests(t *testing.T) {
	e := assistantRuntimeEnv(t)
	_, tok := grantWith(t, e.env, "read")
	agentID, itemID := agentIDByName(t, e, e.Seed.AgentName), itemIDByKey(t, e, e.Seed.RootKey)
	if _, err := e.s.DB.ExecContext(bg, `INSERT INTO requests (id, kind, agent_id, item_id, prompt, options_json, state, created_at)
		VALUES (?, 'question', ?, ?, 'Keep it?', '[]', 'open', ?)`, ids.New("req"), agentID, itemID, db.Millis(time.Now())); err != nil {
		t.Fatal(err)
	}
	out := callTool(t, e.env, tok, "swarm_item_get", map[string]any{"key": e.Seed.RootKey})
	if out.IsError {
		t.Fatalf("get = %+v", out)
	}
	for _, want := range []string{"Root epic", "Story", e.Seed.StoryKey, "root-orchestrator", "Keep it?"} {
		if !strings.Contains(out.Text, want) {
			t.Errorf("item detail lacks %q:\n%.600s", want, out.Text)
		}
	}
	if out.Meta["truncated"] == true {
		t.Errorf("a small item reported truncation")
	}
	if miss := callTool(t, e.env, tok, "swarm_item_get", map[string]any{"key": "NOPE-1"}); !miss.IsError {
		t.Errorf("a missing key = %+v, want an error", miss)
	}
}

func TestItemGetStaysUnderTheCapAndSaysWhenItCutAnything(t *testing.T) {
	e := assistantRuntimeEnv(t)
	_, tok := grantWith(t, e.env, "read")
	for i := range 400 {
		if _, err := e.items.Create(bg, items.CreateInput{Type: items.Task, ParentKey: e.Seed.StoryKey,
			Title: fmt.Sprintf("Child %03d %s", i, strings.Repeat("padding ", 20))}, items.User("board")); err != nil {
			t.Fatal(err)
		}
	}
	out := callTool(t, e.env, tok, "swarm_item_get", map[string]any{"key": e.Seed.StoryKey})
	if out.IsError {
		t.Fatalf("get = %+v", out)
	}
	if len(out.Text) > 64<<10+1024 { // the cap plus its own note
		t.Errorf("item detail is %d bytes, want about 64 KB at most", len(out.Text))
	}
	if note, _ := out.Meta["note"].(string); out.Meta["truncated"] != true || note == "" {
		t.Errorf("a 400-child item came back with truncated=%v and note %q, want truncated and a note", out.Meta["truncated"], note)
	}
	if !strings.Contains(out.Text, "Child 000") {
		t.Errorf("the cut kept none of the children")
	}
}
