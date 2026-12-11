package httpapi

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/ids"
	"github.com/AlexanderTar/swarmrun/internal/runtime"
)

// eventsOf is every stored event of a type, oldest first, with its payload parsed.
func eventsOf(t *testing.T, e *runtimeEnv, typ string) []map[string]any {
	t.Helper()
	rows, err := e.s.DB.QueryContext(bg, `SELECT payload_json FROM events WHERE type = ? ORDER BY seq`, typ)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var p map[string]any
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			t.Fatalf("event payload %s: %v", raw, err)
		}
		out = append(out, p)
	}
	return out
}

// lastEvent is the newest event of typ whose payload field equals value.
func lastEvent(t *testing.T, e *runtimeEnv, typ, field, value string) map[string]any {
	t.Helper()
	evs := eventsOf(t, e, typ)
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i][field] == value {
			return evs[i]
		}
	}
	t.Fatalf("no %s event with %s=%q among %d", typ, field, value, len(evs))
	return nil
}

func wantAttributed(t *testing.T, what string, ev map[string]any, grantID, client string) {
	t.Helper()
	if ev["via"] != "assistant" || ev["grant_id"] != grantID || ev["client_name"] != client {
		t.Errorf("%s event = via %v grant %v client %v, want assistant %s %s", what, ev["via"], ev["grant_id"], ev["client_name"], grantID, client)
	}
}

func wantUnattributed(t *testing.T, what string, ev map[string]any) {
	t.Helper()
	for _, k := range []string{"via", "grant_id", "client_name"} {
		if _, ok := ev[k]; ok {
			t.Errorf("%s event carries %s = %v, want none for a board action", what, k, ev[k])
		}
	}
}

func TestItemAndRequestEventsCarryTheAssistantOnlyForAssistantActions(t *testing.T) {
	e, seed := assistantRequestEnv(t)
	gid, tok := grantWith(t, e.env, "read", "write", "control")

	// item change: one by the board, one by the assistant
	_, boardBody := e.api("POST", "/api/items", map[string]any{"type": "chore", "title": "By the board"})
	boardKey := decode[struct{ Key string }](t, boardBody).Key
	out := callTool(t, e.env, tok, "swarm_item_create", map[string]any{"type": "chore", "title": "By the assistant"})
	assistKey, _ := out.Meta["key"].(string)
	wantUnattributed(t, "board item.changed", lastEvent(t, e, "item.changed", "key", boardKey))
	wantAttributed(t, "assistant item.changed", lastEvent(t, e, "item.changed", "key", assistKey), gid, "muse")
	it := itemByKey(t, e, assistKey)
	callTool(t, e.env, tok, "swarm_item_update", map[string]any{"key": assistKey, "revision": it.Revision, "title": "Renamed"})
	if got := len(eventsOf(t, e, "item.changed")); got < 3 {
		t.Fatalf("only %d item.changed events", got)
	}
	wantAttributed(t, "assistant update", lastEvent(t, e, "item.changed", "key", assistKey), gid, "muse")

	// request answer: the assistant answers one question, the board another
	second := ids.New("req")
	if _, err := e.s.DB.ExecContext(bg, `INSERT INTO requests (id, kind, agent_id, item_id, prompt, options_json, state, created_at)
		SELECT ?, 'question', agent_id, item_id, 'Another?', '[]', 'open', created_at FROM requests WHERE id = ?`, second, seed.QuestionID); err != nil {
		t.Fatal(err)
	}
	if out := callTool(t, e.env, tok, "swarm_requests", map[string]any{"op": "answer", "id": seed.QuestionID, "text": "Yes."}); out.IsError {
		t.Fatalf("assistant answer = %+v", out)
	}
	if code, body := e.api("POST", "/api/requests/"+second+"/answer", map[string]any{"text": "No."}); code != 200 {
		t.Fatalf("board answer = %d %s", code, body)
	}
	wantAttributed(t, "assistant request.resolved", lastEvent(t, e, "request.resolved", "id", seed.QuestionID), gid, "muse")
	wantUnattributed(t, "board request.resolved", lastEvent(t, e, "request.resolved", "id", second))
}

func TestAgentControlEventsCarryTheAssistantOnlyForAssistantActions(t *testing.T) {
	withOwnIPs(t, "192.168.1.20")
	e, seed := newRuntimeServerWith(t, behindTheTunnel)
	gid, tok := grantWith(t, e.env, "read", "control")
	e.s.DB.ExecContext(bg, `UPDATE sessions SET state = 'running'`)
	if out := callTool(t, e.env, tok, "swarm_agents", map[string]any{"op": "pause", "name": "task-worker"}); out.IsError {
		t.Fatalf("assistant pause = %+v", out)
	}
	wantAttributed(t, "assistant agent.changed", lastEvent(t, e, "agent.changed", "name", "task-worker"), gid, "muse")
	if rec := e.post(t, "/api/agents/"+seed.AgentName+"/pause", `{}`); rec.Code != 200 {
		t.Fatalf("board pause = %d %s", rec.Code, rec.Body)
	}
	wantUnattributed(t, "board agent.changed", lastEvent(t, e, "agent.changed", "name", seed.AgentName))
}

type activityRow struct {
	Kind       string `json:"kind"`
	At         int64  `json:"at"`
	Via        string `json:"via"`
	ClientName string `json:"client_name"`
}

func TestItemDetailCarriesAnActivityListFromTheAttributedEvents(t *testing.T) {
	e := assistantRuntimeEnv(t)
	_, tok := grantWith(t, e.env, "read", "write")
	out := callTool(t, e.env, tok, "swarm_item_create", map[string]any{"type": "chore", "title": "Tracked"})
	key, _ := out.Meta["key"].(string)
	it := itemByKey(t, e, key)
	if out := callTool(t, e.env, tok, "swarm_item_update", map[string]any{"key": key, "revision": it.Revision, "brief": "Assistant edit"}); out.IsError {
		t.Fatal(out.Text)
	}
	it = itemByKey(t, e, key)
	if code, body := e.api("PATCH", "/api/items/"+key, map[string]any{"revision": it.Revision, "brief": "Board edit"}); code != 200 {
		t.Fatalf("board edit = %d %s", code, body)
	}
	_, body := e.api("GET", "/api/items/"+key, nil)
	detail := decode[struct{ Activity []activityRow }](t, body)
	var assistant, board int
	for _, r := range detail.Activity {
		if r.Kind != "item.changed" || r.At == 0 {
			t.Errorf("activity row = %+v, want an item.changed with a time", r)
		}
		switch {
		case r.Via == "assistant" && r.ClientName == "muse":
			assistant++
		case r.Via == "" && r.ClientName == "":
			board++
		default:
			t.Errorf("activity row = %+v, want assistant/muse or unattributed", r)
		}
	}
	if assistant != 2 || board != 1 {
		t.Errorf("activity has %d assistant and %d board rows, want 2 (create, edit) and 1 (board edit); body %s", assistant, board, body)
	}
	if len(detail.Activity) > 0 && detail.Activity[0].Via != "" {
		t.Errorf("newest row is %+v, want the board's edit first", detail.Activity[0])
	}
}

// A board edit is the user's own action: its activity row says so, so the web can read "You" only when
// the user acted. An assistant's row stays an assistant's, with no user actor.
func TestActivityRowsNameTheUserOnlyForWhatTheUserDid(t *testing.T) {
	e := assistantRuntimeEnv(t)
	_, tok := grantWith(t, e.env, "read", "write")
	out := callTool(t, e.env, tok, "swarm_item_create", map[string]any{"type": "chore", "title": "Who did it"})
	key, _ := out.Meta["key"].(string)
	it := itemByKey(t, e, key)
	if code, body := e.api("PATCH", "/api/items/"+key, map[string]any{"revision": it.Revision, "brief": "Board edit"}); code != 200 {
		t.Fatalf("board edit = %d %s", code, body)
	}
	_, body := e.api("GET", "/api/items/"+key, nil)
	detail := decode[struct {
		Activity []struct {
			Via   string `json:"via"`
			Actor string `json:"actor"`
		}
	}](t, body)
	if len(detail.Activity) != 2 {
		t.Fatalf("activity = %s, want the assistant's create and the board's edit", body)
	}
	if got := detail.Activity[0]; got.Via != "" || got.Actor != "user" {
		t.Errorf("board edit row = %+v, want actor user", got)
	}
	if got := detail.Activity[1]; got.Via != "assistant" || got.Actor != "" {
		t.Errorf("assistant row = %+v, want via assistant and no user actor", got)
	}
}

type createdBy struct {
	ClientName string `json:"client_name"`
}

func TestAssistantCreatedItemsAreMarkedInTheListBoardAndDetailPayloads(t *testing.T) {
	e := assistantRuntimeEnv(t)
	_, tok := grantWith(t, e.env, "read", "write")
	out := callTool(t, e.env, tok, "swarm_item_create", map[string]any{"type": "chore", "title": "From the assistant"})
	assistKey, _ := out.Meta["key"].(string)
	_, boardBody := e.api("POST", "/api/items", map[string]any{"type": "chore", "title": "From the board"})
	boardKey := decode[struct{ Key string }](t, boardBody).Key

	type wire struct {
		Key                string     `json:"key"`
		CreatedByAssistant *createdBy `json:"created_by_assistant"`
	}
	check := func(what string, items []wire) {
		t.Helper()
		got := map[string]*createdBy{}
		for _, it := range items {
			got[it.Key] = it.CreatedByAssistant
		}
		if c, ok := got[assistKey]; !ok || c == nil || c.ClientName != "muse" {
			t.Errorf("%s: assistant-made %s = %+v, want created_by_assistant muse", what, assistKey, c)
		}
		if c, ok := got[boardKey]; !ok || c != nil {
			t.Errorf("%s: board-made %s = %+v, want null", what, boardKey, c)
		}
	}
	for _, view := range []string{"flat", "board", "tree"} {
		_, body := e.api("GET", "/api/items?view="+view, nil)
		check(view, decode[struct{ Items []wire }](t, body).Items)
	}
	_, body := e.api("GET", "/api/items/"+assistKey, nil)
	if d := decode[struct{ Item wire }](t, body); d.Item.CreatedByAssistant == nil || d.Item.CreatedByAssistant.ClientName != "muse" {
		t.Errorf("detail item = %+v, want created_by_assistant muse", d.Item)
	}
	// the assistant's compact listing does not need it (rows are key/title/status only)
	if strings.Contains(out.Text, "created_by") {
		t.Errorf("create answer leaks attribution fields: %s", out.Text)
	}
}

func TestSpikeCreationAndOrchestratorStartsByAnAssistantAreAttributed(t *testing.T) {
	e := assistantRuntimeEnv(t)
	gid, tok := grantWith(t, e.env, "read", "write", "control")

	out, status, body := apiCall(t, e.env, tok, "POST", "/api/spikes", map[string]any{"body": map[string]any{
		"name": "Look into it", "intent": "debug", "agent": "fake", "model": "fake-1", "request": "A crash."}})
	if out.IsError || status != 200 {
		t.Fatalf("spike = %+v status %d %s", out, status, body)
	}
	spike := decode[struct {
		Item struct {
			Key                string     `json:"key"`
			CreatedByAssistant *createdBy `json:"created_by_assistant"`
		}
	}](t, []byte(body)).Item
	if spike.CreatedByAssistant == nil || spike.CreatedByAssistant.ClientName != "muse" {
		t.Errorf("spike item = %+v, want created_by_assistant muse", spike)
	}
	wantAttributed(t, "spike item.changed", lastEvent(t, e, "item.changed", "key", spike.Key), gid, "muse")

	// starting a Draft chore promotes it to Ready first: that change is the assistant's too
	made := callTool(t, e.env, tok, "swarm_item_create", map[string]any{"type": "chore", "title": "Draft to start"})
	key, _ := made.Meta["key"].(string)
	if out := callTool(t, e.env, tok, "swarm_item_start", map[string]any{"key": key}); out.IsError {
		t.Fatalf("start = %+v", out)
	}
	wantAttributed(t, "promote item.changed", lastEvent(t, e, "item.changed", "key", key), gid, "muse")
}

// Closing an item as resolved by another is an assistant action too, and it shows in the item's activity.
func TestItemDetailActivityShowsAnAssistantsResolvedByClose(t *testing.T) {
	e := assistantRuntimeEnv(t)
	_, tok := grantWith(t, e.env, "read", "write", "approve")
	bug := callTool(t, e.env, tok, "swarm_item_create", map[string]any{"type": "bug", "title": "Broken"}).Meta["key"].(string)
	fix := callTool(t, e.env, tok, "swarm_item_create", map[string]any{"type": "chore", "title": "Fix"}).Meta["key"].(string)
	if _, err := e.s.DB.ExecContext(bg, `UPDATE items SET status = 'done' WHERE key = ?`, fix); err != nil {
		t.Fatal(err)
	}
	out, status, body := apiCall(t, e.env, tok, "PATCH", "/api/items/"+bug, map[string]any{
		"body": map[string]any{"status": "done", "resolved_by": fix, "revision": itemByKey(t, e, bug).Revision}})
	if out.IsError || status != 200 {
		t.Fatalf("resolve = %d %s (%+v)", status, body, out)
	}
	_, detailBody := e.api("GET", "/api/items/"+bug, nil)
	for _, r := range decode[struct{ Activity []activityRow }](t, detailBody).Activity {
		if r.Kind == "item.resolved" && r.Via == "assistant" && r.ClientName == "muse" {
			return
		}
	}
	t.Errorf("activity lacks the assistant's item.resolved row: %s", detailBody)
}

// activityActor edits an item's brief with the daemon token (plus any extra headers) and returns
// the actor the newest activity row names.
func activityActor(t *testing.T, e *runtimeEnv, headers ...string) (actor, name string) {
	t.Helper()
	_, body := e.api("POST", "/api/items", map[string]any{"type": "chore", "title": "Who edited"})
	key := decode[struct{ Key string }](t, body).Key
	it := itemByKey(t, e, key)
	if code, out := e.call("PATCH", "/api/items/"+key, map[string]any{"revision": it.Revision, "brief": "Edited"}, daemonToken, headers...); code != 200 {
		t.Fatalf("edit = %d %s", code, out)
	}
	_, body = e.api("GET", "/api/items/"+key, nil)
	detail := decode[struct {
		Activity []struct {
			Actor     string `json:"actor"`
			ActorName string `json:"actor_name"`
		}
	}](t, body)
	if len(detail.Activity) == 0 {
		t.Fatalf("no activity in %s", body)
	}
	return detail.Activity[0].Actor, detail.Activity[0].ActorName
}

// The daemon token is the user's from the board and a person's terminal, but an agent's own swarm CLI
// call carries the agent's session, and the activity then names that agent instead of "You".
func TestAnAgentsCLIWriteIsAttributedToTheAgentNotTheUser(t *testing.T) {
	e, seed := newRuntimeServer(t)
	var itemID, rootID string
	if err := e.s.DB.QueryRowContext(bg, `SELECT id, root_id FROM items WHERE key = ?`, seed.TaskKey).Scan(&itemID, &rootID); err != nil {
		t.Fatal(err)
	}
	agentID := seedAgent(t, e, runtime.RoleCoder, itemID, rootID, "", "doc-writer")
	ses, _ := seedSession(t, e, agentID, "doc-writer", 1, "running")

	if actor, name := activityActor(t, e); actor != "user" || name != "" {
		t.Errorf("board or terminal write = %q %q, want the user", actor, name)
	}
	if actor, name := activityActor(t, e, "X-Swarm-Session", ses); actor != "agent" || name != "doc-writer" {
		t.Errorf("write from inside the agent = %q %q, want agent doc-writer", actor, name)
	}
	// A session id nobody holds is no proof of anything: it must not read as the user or as an agent.
	if actor, name := activityActor(t, e, "X-Swarm-Session", "ses_unknown"); actor != "" || name != "" {
		t.Errorf("write claiming an unknown session = %q %q, want no actor", actor, name)
	}
}
