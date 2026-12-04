package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// seen is one request the fake board served.
type seen struct {
	Method, Path string
	Query        url.Values
	Body         map[string]any
	Via          string
}

// board is a fake board API: canned answers by "METHOD path", every request recorded.
type board struct {
	mu      sync.Mutex
	answers map[string]answer
	log     []seen
}

type answer struct {
	status int
	body   string
}

func (b *board) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	b.mu.Lock()
	b.log = append(b.log, seen{r.Method, r.URL.Path, r.URL.Query(), body, r.Header.Get("X-Swarm-Via")})
	a, ok := b.answers[r.Method+" "+r.URL.Path]
	b.mu.Unlock()
	if !ok {
		a = answer{http.StatusNotFound, `{"error":{"message":"No such thing."}}`}
	}
	w.WriteHeader(a.status)
	io.WriteString(w, a.body)
}

func (b *board) last(t *testing.T) seen {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.log) == 0 {
		t.Fatal("the board saw no request")
	}
	return b.log[len(b.log)-1]
}

func (b *board) calls() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.log)
}

// openRoutes lets every route through, needing the scope its method implies.
type openRoutes struct{ routes []RouteInfo }

func (o openRoutes) Resolve(_ context.Context, method, path string, _ []byte) (Resolution, error) {
	if strings.HasPrefix(path, "/api/secret") {
		return Resolution{}, ErrUnknownRoute
	}
	need := Read
	if method != http.MethodGet {
		need = Write
	}
	if strings.HasSuffix(path, "/pane") {
		need = Admin
	}
	return Resolution{Pattern: method + " " + path, Need: []Scope{need}}, nil
}

func (o openRoutes) List() []RouteInfo { return o.routes }

// tools connects an MCP client to the assistant's tool set over a principal holding scopes.
type tools struct {
	t  *testing.T
	cs *mcp.ClientSession
}

func connect(t *testing.T, b *board, routes []RouteInfo, scopes ...Scope) tools {
	t.Helper()
	d := &Dispatcher{Routes: openRoutes{routes}, Handler: b, Version: "test"}
	srv := d.MCPServer(Principal{GrantID: "gnt_1", ClientName: "Muse", Scopes: scopes})
	ct, st := mcp.NewInMemoryTransports()
	ctx := t.Context()
	ss, err := srv.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return tools{t, cs}
}

// call runs a tool and returns its structured answer, its text and whether it was an error.
func (c tools) call(name string, args any) (out map[string]any, text string, isErr bool) {
	c.t.Helper()
	res, err := c.cs.CallTool(c.t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		c.t.Fatalf("%s: %v", name, err)
	}
	for _, ct := range res.Content {
		if tc, ok := ct.(*mcp.TextContent); ok {
			text += tc.Text
		}
	}
	if res.StructuredContent != nil {
		b, _ := json.Marshal(res.StructuredContent)
		_ = json.Unmarshal(b, &out)
	}
	return out, text, res.IsError
}

func ok(body string) answer { return answer{http.StatusOK, body} }

func TestSwarmAPIAnswersWithStatusAndRefusesWhatTheScopesDoNotCover(t *testing.T) {
	b := &board{answers: map[string]answer{
		"GET /api/items/X": ok(`{"key":"X"}`),
		"POST /api/items":  {http.StatusBadRequest, `{"error":{"message":"title is required"}}`},
	}}
	c := connect(t, b, nil, Read)

	meta, text, isErr := c.call("swarm_api", map[string]any{"method": "GET", "path": "/api/items/X",
		"query": map[string]any{"n": 3, "flag": true, "q": "a b", "frac": 1.5}})
	if isErr || !strings.HasPrefix(text, "HTTP 200\n") || !strings.Contains(text, `{"key":"X"}`) || meta["status"] != float64(200) {
		t.Fatalf("answer = %q err=%v meta=%v", text, isErr, meta)
	}
	if q := b.last(t).Query; q.Get("n") != "3" || q.Get("flag") != "true" || q.Get("q") != "a b" || q.Get("frac") != "1.5" {
		t.Errorf("query = %v", q)
	}

	_, _, isErr = c.call("swarm_api", map[string]any{"method": "GET", "path": "/api/items/X", "query": map[string]any{"bad": []any{1}}})
	if !isErr {
		t.Error("a list as a query value must be refused")
	}

	before := b.calls()
	_, text, isErr = c.call("swarm_api", map[string]any{"method": "POST", "path": "/api/items", "body": map[string]any{"title": "x"}})
	if !isErr || !strings.Contains(text, "write") || b.calls() != before {
		t.Errorf("a read-only grant wrote: err=%v text=%q calls %d->%d", isErr, text, before, b.calls())
	}
	_, text, isErr = c.call("swarm_api", map[string]any{"method": "GET", "path": "/api/secret/x"})
	if !isErr || !strings.Contains(text, "Unknown API route.") {
		t.Errorf("a route the table forbids: err=%v text=%q", isErr, text)
	}

	w := connect(t, b, nil, Read, Write)
	_, text, isErr = w.call("swarm_api", map[string]any{"method": "POST", "path": "/api/items", "body": map[string]any{"title": "x", "via": "cli", "Via": "cli", "VIA": "cli"}})
	if !isErr || !strings.HasPrefix(text, "HTTP 400\n") {
		t.Errorf("a 4xx answer must be a tool error that still shows the status: %q", text)
	}
	s := b.last(t)
	if s.Via != "assistant" || s.Body["via"] != "assistant" {
		t.Errorf("via = %v (header %q), want assistant", s.Body["via"], s.Via)
	}
	for k := range s.Body {
		if strings.EqualFold(k, "via") && k != "via" {
			t.Errorf("a caller-supplied %q survived beside the real via: %v", k, s.Body)
		}
	}
}

func TestSwarmAPICutsAnswersAtTheLimitOnACharacterBoundary(t *testing.T) {
	big := "a" + strings.Repeat("é", MaxResponseBytes) // the odd first byte puts the limit inside a two-byte character
	small := strings.Repeat("a", 100)
	b := &board{answers: map[string]answer{"GET /api/big": ok(big), "GET /api/small": ok(small)}}
	c := connect(t, b, nil, Read)

	meta, text, _ := c.call("swarm_api", map[string]any{"method": "GET", "path": "/api/big"})
	if meta["truncated"] != true || meta["total_bytes"] != float64(len(big)) {
		t.Fatalf("meta = %v", meta)
	}
	if !utf8.ValidString(text) {
		t.Error("the cut split a character")
	}
	head, note, _ := strings.Cut(strings.TrimPrefix(text, "HTTP 200\n"), "\n[Cut short")
	if len(head) > MaxResponseBytes || len(head) < MaxResponseBytes-3 {
		t.Errorf("shown %d bytes, want just under %d", len(head), MaxResponseBytes)
	}
	if !strings.Contains(note, fmt.Sprintf("of %d bytes", len(big))) {
		t.Errorf("the note must say the full size: %q", note)
	}

	meta, text, _ = c.call("swarm_api", map[string]any{"method": "GET", "path": "/api/small"})
	if meta["truncated"] == true || strings.Contains(text, "Cut short") || !strings.HasSuffix(text, small) {
		t.Errorf("a small answer was cut: %v", meta)
	}
}

func TestSwarmAPIRoutesListsOnlyWhatTheGrantMayCall(t *testing.T) {
	routes := []RouteInfo{{"GET", "/api/items", Read}, {"POST", "/api/items", Write}, {"GET", "/api/agents/{name}/pane", Admin}}
	c := connect(t, &board{}, routes, Read, Write)
	out, _, _ := c.call("swarm_api_routes", map[string]any{})
	list, _ := out["routes"].([]any)
	if len(list) != 2 {
		t.Fatalf("routes = %v, want the read and write routes only", out)
	}
	for _, r := range list {
		if r.(map[string]any)["scope"] == "admin" {
			t.Errorf("an admin route was listed to a grant without admin: %v", r)
		}
	}
}

func TestItemsListAsksForCompactRowsAndClampsLimit(t *testing.T) {
	b := &board{answers: map[string]answer{
		"GET /api/items": ok(`{"items":[{"key":"TASK-1","type":"task","title":"T","status":"ready","priority":2,"updated_at":9,"open_requests":1}],"next_cursor":"c2"}`),
	}}
	c := connect(t, b, nil, Read)
	out, _, isErr := c.call("swarm_items_list", map[string]any{"status": "draft", "type": "bug", "root": "EPIC-1", "q": "login", "cursor": "c1", "limit": 7})
	rows, _ := out["items"].([]any)
	if isErr || len(rows) != 1 || out["next_cursor"] != "c2" || rows[0].(map[string]any)["open_requests"] != float64(1) {
		t.Fatalf("out = %v err=%v", out, isErr)
	}
	q := b.last(t).Query
	for k, v := range map[string]string{"view": "compact", "status": "draft", "type": "bug", "root": "EPIC-1", "q": "login", "cursor": "c1", "limit": "7"} {
		if q.Get(k) != v {
			t.Errorf("query %s = %q, want %q", k, q.Get(k), v)
		}
	}

	c.call("swarm_items_list", map[string]any{"limit": -5})
	if got := b.last(t).Query.Get("limit"); got != "1" {
		t.Errorf("a negative limit must be raised to 1, sent %q", got)
	}

	c.call("swarm_items_list", map[string]any{})
	q = b.last(t).Query
	if q.Has("limit") || q.Has("status") || q.Get("view") != "compact" {
		t.Errorf("an empty call must send only view=compact: %v", q)
	}

	b.answers["GET /api/items"] = ok(`{"items":null,"next_cursor":""}`)
	out, _, _ = c.call("swarm_items_list", map[string]any{})
	if rows, isList := out["items"].([]any); !isList || len(rows) != 0 {
		t.Errorf("an empty page must be an empty list, got %v", out["items"])
	}
}

func TestItemGetKeepsLiveAgentsAndTheirLatestCheckpointOnly(t *testing.T) {
	b := &board{answers: map[string]answer{
		"GET /api/items/TASK-9": ok(`{"item":{"key":"TASK-9","title":"T","secret_field":"x"},
			"children":[{"key":"TASK-10","type":"task","title":"c","status":"ready","priority":0,"extra":1}],
			"agents":[{"name":"a1","state":"working","role":"coder"},{"name":"a2","state":"finished"},{"name":"a3","state":"acknowledged"}],
			"requests":[{"id":"r1","kind":"question","prompt":"p","state":"open","junk":1}]}`),
		"GET /api/items/TASK-9/checkpoints": ok(`[{"id":"c3","agent_name":"a1","kind":"progress","summary":"newest"},
			{"id":"c2","agent_name":"a1","kind":"accepted","summary":"older"},
			{"id":"c1","agent_name":null,"kind":"note","summary":"nobody"}]`),
	}}
	c := connect(t, b, nil, Read)
	out, _, isErr := c.call("swarm_item_get", map[string]any{"key": "TASK-9"})
	if isErr {
		t.Fatalf("error: %v", out)
	}
	item := out["item"].(map[string]any)
	if _, leaked := item["secret_field"]; leaked || item["key"] != "TASK-9" {
		t.Errorf("item = %v", item)
	}
	if _, leaked := out["children"].([]any)[0].(map[string]any)["extra"]; leaked {
		t.Error("a child field outside the compact set leaked")
	}
	agents := out["agents"].([]any)
	if len(agents) != 1 || agents[0].(map[string]any)["name"] != "a1" {
		t.Errorf("agents = %v, want the live one only", agents)
	}
	cps := out["latest_checkpoints"].([]any)
	if len(cps) != 1 || cps[0].(map[string]any)["summary"] != "newest" {
		t.Errorf("checkpoints = %v, want a1's newest only", cps)
	}
	if out["truncated"] != false {
		t.Errorf("a small item was truncated")
	}

	// no live agent: the checkpoints are not even fetched, and the lists are empty, not null
	b.answers["GET /api/items/TASK-8"] = ok(`{"item":{"key":"TASK-8"},"agents":[{"name":"z","state":"finished"}]}`)
	before := b.calls()
	out, _, _ = c.call("swarm_item_get", map[string]any{"key": "TASK-8"})
	if b.calls() != before+1 {
		t.Errorf("made %d requests for an item with no live agent, want 1", b.calls()-before)
	}
	if l, isList := out["latest_checkpoints"].([]any); !isList || len(l) != 0 {
		t.Errorf("latest_checkpoints = %v", out["latest_checkpoints"])
	}

	if _, text, isErr := c.call("swarm_item_get", map[string]any{"key": ""}); !isErr || !strings.Contains(text, "key is required") {
		t.Errorf("empty key: err=%v %q", isErr, text)
	}
	if _, text, isErr := c.call("swarm_item_get", map[string]any{"key": "NOPE-1"}); !isErr || !strings.Contains(text, "No such thing.") {
		t.Errorf("a board error must reach the assistant in the board's words: %q", text)
	}
}

func TestItemGetCapsAHugeItemAndSaysWhatWasLeftOut(t *testing.T) {
	var kids []string
	for i := range 600 {
		kids = append(kids, fmt.Sprintf(`{"key":"TASK-%d","type":"task","title":%q,"status":"ready","priority":0}`, i, strings.Repeat("x", 200)))
	}
	b := &board{answers: map[string]answer{
		"GET /api/items/EPIC-1": ok(`{"item":{"key":"EPIC-1","title":"E"},"children":[` + strings.Join(kids, ",") + `],"requests":[{"id":"r1","kind":"question","prompt":"keep me","state":"open"}]}`),
	}}
	c := connect(t, b, nil, Read)
	out, _, isErr := c.call("swarm_item_get", map[string]any{"key": "EPIC-1"})
	if isErr || out["truncated"] != true {
		t.Fatalf("err=%v truncated=%v", isErr, out["truncated"])
	}
	raw, _ := json.Marshal(out)
	if len(raw) > MaxItemBytes+512 { // structured output re-marshals the same value; allow field-order slack
		t.Errorf("answer is %d bytes, cap is %d", len(raw), MaxItemBytes)
	}
	children := out["children"].([]any)
	if len(children) == 0 || len(children) >= 600 {
		t.Errorf("children kept = %d, want some but not all", len(children))
	}
	if reqs := out["requests"].([]any); len(reqs) != 1 {
		t.Errorf("requests were cut before children were exhausted: %v", reqs)
	}
	if note, _ := out["note"].(string); !strings.Contains(note, "of 600 children") {
		t.Errorf("note = %q, want it to say how many children were kept", note)
	}
}

func TestItemCreateRulesAndTwoStepReady(t *testing.T) {
	b := &board{answers: map[string]answer{
		"POST /api/items":         {http.StatusCreated, `{"key":"TASK-5","type":"task","title":"T","status":"draft","revision":3}`},
		"PATCH /api/items/TASK-5": ok(`{"key":"TASK-5","type":"task","title":"T","status":"ready","revision":4}`),
	}}
	c := connect(t, b, nil, Read, Write)

	if _, text, isErr := c.call("swarm_item_create", map[string]any{"type": "spike", "title": "s"}); !isErr || !strings.Contains(text, "spike") || b.calls() != 0 {
		t.Errorf("a spike must be refused before any call: err=%v %q calls=%d", isErr, text, b.calls())
	}
	if _, text, isErr := c.call("swarm_item_create", map[string]any{"type": "task", "title": "s", "status": "done"}); !isErr || !strings.Contains(text, "draft or ready") || b.calls() != 0 {
		t.Errorf("status done must be refused: %q", text)
	}

	out, _, isErr := c.call("swarm_item_create", map[string]any{"type": "task", "title": "T", "brief": "b", "acceptance": []string{"a1"}, "parent": "STORY-1"})
	if isErr || out["status"] != "draft" || b.calls() != 1 {
		t.Fatalf("draft create: %v err=%v calls=%d", out, isErr, b.calls())
	}
	if s := b.last(t); s.Body["parent_key"] != "STORY-1" || s.Body["brief"] != "b" || s.Body["type"] != "task" {
		t.Errorf("create body = %v", s.Body)
	}

	out, _, isErr = c.call("swarm_item_create", map[string]any{"type": "task", "title": "T", "status": "ready"})
	if isErr || out["status"] != "ready" || out["revision"] != float64(4) {
		t.Fatalf("ready create: %v err=%v", out, isErr)
	}
	if s := b.last(t); s.Method != "PATCH" || s.Body["revision"] != float64(3) || s.Body["status"] != "ready" {
		t.Errorf("the Ready step must patch with the revision the create returned: %+v", s)
	}

	b.answers["PATCH /api/items/TASK-5"] = answer{http.StatusConflict, `{"error":{"message":"Parent is not ready."}}`}
	_, text, isErr := c.call("swarm_item_create", map[string]any{"type": "task", "title": "T", "status": "ready"})
	if !isErr || !strings.Contains(text, "TASK-5 was created as Draft") || !strings.Contains(text, "Parent is not ready.") {
		t.Errorf("a failed Ready step must say the item exists as Draft: %q", text)
	}
}

func TestItemUpdateSendsOnlyTheFieldsTheAssistantSet(t *testing.T) {
	b := &board{answers: map[string]answer{"PATCH /api/items/TASK-5": ok(`{"key":"TASK-5","type":"task","title":"New","status":"ready","revision":8}`)}}
	c := connect(t, b, nil, Read, Write)
	out, _, isErr := c.call("swarm_item_update", map[string]any{"key": "TASK-5", "revision": 7, "title": "New", "brief": "", "priority": 0})
	if isErr || out["title"] != "New" || out["revision"] != float64(8) {
		t.Fatalf("out=%v err=%v", out, isErr)
	}
	s := b.last(t)
	if s.Body["revision"] != float64(7) || s.Body["title"] != "New" {
		t.Errorf("body = %v", s.Body)
	}
	if v, has := s.Body["brief"]; !has || v != "" {
		t.Errorf("an explicit empty brief must be sent so it clears the field: %v", s.Body)
	}
	if v, has := s.Body["priority"]; !has || v != float64(0) {
		t.Errorf("an explicit priority 0 must be sent: %v", s.Body)
	}
	for _, unset := range []string{"status", "acceptance"} {
		if _, has := s.Body[unset]; has {
			t.Errorf("%s was sent although the assistant did not set it: %v", unset, s.Body)
		}
	}
}

func TestItemStartNamesTheOrchestratorAndNeedsTheKey(t *testing.T) {
	b := &board{answers: map[string]answer{"POST /api/items/EPIC-2/orchestrator": {http.StatusCreated, `{"name":"epic-2-orch","state":"starting"}`}}}
	c := connect(t, b, nil, Read, Write)
	out, _, isErr := c.call("swarm_item_start", map[string]any{"key": "EPIC-2"})
	if isErr || out["agent"] != "epic-2-orch" || out["state"] != "starting" || out["key"] != "EPIC-2" {
		t.Fatalf("out=%v err=%v", out, isErr)
	}
	b.answers["POST /api/items/EPIC-2/orchestrator"] = answer{http.StatusCreated, `not json`}
	if _, text, isErr := c.call("swarm_item_start", map[string]any{"key": "EPIC-2"}); !isErr || !strings.Contains(text, "could not be read") {
		t.Errorf("an unreadable answer: %q", text)
	}
}

func TestRequestsOpsGoToTheirRoutesAndDemandTheUsersWords(t *testing.T) {
	b := &board{answers: map[string]answer{}}
	for _, m := range []string{"GET /api/requests", "POST /api/requests/r1/answer", "POST /api/requests/r1/request-changes",
		"POST /api/requests/r1/approve", "POST /api/requests/r1/confirm-repos", "POST /api/requests/r1/close-spike"} {
		b.answers[m] = ok(`{"done":true}`)
	}
	c := connect(t, b, nil, Read, Write)

	if out, _, isErr := c.call("swarm_requests", map[string]any{"op": "list", "kind": "question"}); isErr || out["data"] == nil || b.last(t).Query.Get("kind") != "question" {
		t.Fatalf("list: %v err=%v", out, isErr)
	}
	cases := []struct {
		args   map[string]any
		method string
		suffix string
		field  string
		want   any
	}{
		{map[string]any{"op": "answer", "id": "r1", "text": "yes"}, "POST", "/answer", "text", "yes"},
		{map[string]any{"op": "request_changes", "id": "r1", "comment": "fix"}, "POST", "/request-changes", "comment", "fix"},
		{map[string]any{"op": "approve", "id": "r1", "comment": "I approve", "section_sha256": "abc", "artifact_revision": 2}, "POST", "/approve", "section_sha256", "abc"},
		{map[string]any{"op": "confirm_repos", "id": "r1", "comment": "ok", "repos": []string{"a"}, "repos_version": 4}, "POST", "/confirm-repos", "repos_version", float64(4)},
		{map[string]any{"op": "close_spike", "id": "r1"}, "POST", "/close-spike", "", nil},
	}
	for _, tc := range cases {
		t.Run(tc.args["op"].(string), func(t *testing.T) {
			if _, text, isErr := c.call("swarm_requests", tc.args); isErr {
				t.Fatalf("error: %s", text)
			}
			s := b.last(t)
			if s.Method != tc.method || s.Path != "/api/requests/r1"+tc.suffix {
				t.Errorf("went to %s %s", s.Method, s.Path)
			}
			if tc.field != "" && s.Body[tc.field] != tc.want {
				t.Errorf("body[%s] = %v, want %v", tc.field, s.Body[tc.field], tc.want)
			}
		})
	}

	before := b.calls()
	for name, args := range map[string]map[string]any{
		"approve without the user's words":       {"op": "approve", "id": "r1"},
		"confirm_repos without the user's words": {"op": "confirm_repos", "id": "r1"},
		"missing id":                             {"op": "answer", "text": "x"},
		"unknown op":                             {"op": "delete", "id": "r1"},
	} {
		if _, text, isErr := c.call("swarm_requests", args); !isErr || text == "" {
			t.Errorf("%s was not refused", name)
		}
	}
	if b.calls() != before {
		t.Errorf("refused calls reached the board (%d requests)", b.calls()-before)
	}
}

func TestAgentsListFlattensTheTreeAndOpsPickTheirRoutes(t *testing.T) {
	tree := `[{"name":"orch","role":"orchestrator","state":"working","item_key":"EPIC-1","secret":"s",
		"children":[{"name":"coder","role":"coder","state":"working","parent_name":"orch","children":[{"name":"deep","state":"idle"}]}],
		"finished":[{"name":"old","state":"finished"}]}]`
	b := &board{answers: map[string]answer{
		"GET /api/agents":              ok(tree),
		"GET /api/agents/coder/pane":   ok(`{"text":"hello"}`),
		"POST /api/agents/coder/pause": ok(`{}`), "POST /api/agents/coder/retry": ok(`{}`), "POST /api/agents/coder/cancel": ok(`{}`),
	}}
	c := connect(t, b, nil, Read, Write, Admin)

	out, _, isErr := c.call("swarm_agents", map[string]any{"op": "list", "state": "all", "root": "EPIC-1"})
	rows, _ := out["data"].([]any)
	var names []string
	for _, r := range rows {
		m := r.(map[string]any)
		names = append(names, m["name"].(string))
		if _, leaked := m["secret"]; leaked {
			t.Error("a field outside the compact set leaked")
		}
	}
	if isErr || strings.Join(names, ",") != "orch,coder,deep,old" {
		t.Fatalf("names = %v err=%v", names, isErr)
	}
	if q := b.last(t).Query; q.Get("state") != "all" || q.Get("root") != "EPIC-1" {
		t.Errorf("list query = %v", q)
	}

	c.call("swarm_agents", map[string]any{"op": "pane", "name": "coder", "lines": 40})
	if s := b.last(t); s.Method != "GET" || s.Path != "/api/agents/coder/pane" || s.Query.Get("lines") != "40" {
		t.Errorf("pane = %+v", s)
	}
	c.call("swarm_agents", map[string]any{"op": "retry", "name": "coder", "note": "try again"})
	if s := b.last(t); s.Path != "/api/agents/coder/retry" || s.Body["note"] != "try again" {
		t.Errorf("retry = %+v", s)
	}
	c.call("swarm_agents", map[string]any{"op": "pause", "name": "coder", "scope": "agent"})
	if s := b.last(t); s.Path != "/api/agents/coder/pause" || s.Body["scope"] != "agent" {
		t.Errorf("pause = %+v", s)
	}
	c.call("swarm_agents", map[string]any{"op": "cancel", "name": "coder"})
	if s := b.last(t); s.Path != "/api/agents/coder/cancel" || s.Method != "POST" {
		t.Errorf("cancel = %+v", s)
	}

	before := b.calls()
	for name, args := range map[string]map[string]any{"missing name": {"op": "pause"}, "unknown op": {"op": "kill", "name": "coder"}} {
		if _, _, isErr := c.call("swarm_agents", args); !isErr {
			t.Errorf("%s was not refused", name)
		}
	}
	if b.calls() != before {
		t.Error("a refused call reached the board")
	}

	// the pane can hold secrets: a grant without admin never reaches it
	nc := connect(t, b, nil, Read, Write)
	if _, text, isErr := nc.call("swarm_agents", map[string]any{"op": "pane", "name": "coder"}); !isErr || !strings.Contains(text, "admin") {
		t.Errorf("pane without admin: err=%v %q", isErr, text)
	}
}

func TestOpAnswersAreCutAtTheLimitAndNeverMidCharacter(t *testing.T) {
	big := `{"text":"` + strings.Repeat("é", MaxResponseBytes) + `"}`
	b := &board{answers: map[string]answer{"GET /api/artifacts/a1": ok(big), "GET /api/artifacts/a2": ok(`{"markdown":"# hi"}`)}}
	c := connect(t, b, nil, Read)

	out, _, isErr := c.call("swarm_artifact_get", map[string]any{"id": "a1", "revision": 3, "section": "s1"})
	data, _ := out["data"].(string)
	if isErr || out["truncated"] != true || !utf8.ValidString(data) || !strings.Contains(data, "Cut short") {
		t.Fatalf("truncated=%v valid=%v err=%v", out["truncated"], utf8.ValidString(data), isErr)
	}
	if head, _, _ := strings.Cut(data, "\n[Cut short"); len(head) > MaxResponseBytes || len(head) < MaxResponseBytes-3 {
		t.Errorf("shown %d bytes", len(head))
	}
	if q := b.last(t).Query; q.Get("revision") != "3" || q.Get("section") != "s1" {
		t.Errorf("query = %v", q)
	}

	out, _, _ = c.call("swarm_artifact_get", map[string]any{"id": "a2"})
	if m, _ := out["data"].(map[string]any); m["markdown"] != "# hi" || out["truncated"] == true {
		t.Errorf("a small answer must come back as JSON data: %v", out)
	}
	if q := b.last(t).Query; q.Has("revision") || q.Has("section") {
		t.Errorf("unset revision and section must not be sent: %v", q)
	}
	if _, _, isErr := c.call("swarm_artifact_get", map[string]any{"id": ""}); !isErr {
		t.Error("an empty id was accepted")
	}
}

func TestNotificationsOps(t *testing.T) {
	b := &board{answers: map[string]answer{
		"GET /api/notifications": ok(`[{"id":"n1"}]`), "POST /api/notifications/n1/read": ok(`{}`), "POST /api/notifications/read-all": ok(`{}`),
	}}
	c := connect(t, b, nil, Read, Write)
	c.call("swarm_notifications", map[string]any{"op": "list", "unread": true, "limit": 5})
	if q := b.last(t).Query; q.Get("unread") != "1" || q.Get("limit") != "5" {
		t.Errorf("list query = %v", q)
	}
	c.call("swarm_notifications", map[string]any{"op": "read", "id": "n1"})
	if s := b.last(t); s.Method != "POST" || s.Path != "/api/notifications/n1/read" {
		t.Errorf("read = %+v", s)
	}
	c.call("swarm_notifications", map[string]any{"op": "read_all"})
	if s := b.last(t); s.Path != "/api/notifications/read-all" {
		t.Errorf("read_all = %+v", s)
	}
	before := b.calls()
	for _, args := range []map[string]any{{"op": "read"}, {"op": "delete"}} {
		if _, _, isErr := c.call("swarm_notifications", args); !isErr {
			t.Errorf("%v was not refused", args)
		}
	}
	if b.calls() != before {
		t.Error("a refused call reached the board")
	}

	ro := connect(t, b, nil, Read)
	if _, text, isErr := ro.call("swarm_notifications", map[string]any{"op": "read_all"}); !isErr || !strings.Contains(text, "write") {
		t.Errorf("marking read needs write: err=%v %q", isErr, text)
	}
}

func TestResultOKBodyUsesTheBoardsMessage(t *testing.T) {
	// An error must carry the board's own message when it sent one, and the HTTP status either way.
	for _, tc := range []struct {
		r        Result
		wantErr  bool
		contains []string
	}{
		{Result{Status: 204}, false, nil},
		{Result{Status: 409, Body: []byte(`{"error":{"message":"Stale revision."}}`)}, true, []string{"Stale revision.", "409"}},
		{Result{Status: 502, Body: []byte(`<html>`)}, true, []string{"502"}},
	} {
		b, err := tc.r.OKBody()
		if len(b) != 0 || (err != nil) != tc.wantErr {
			t.Errorf("status %d: body=%q err=%v, want error=%v", tc.r.Status, b, err, tc.wantErr)
			continue
		}
		for _, part := range tc.contains {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("status %d: err=%q, want it to mention %q", tc.r.Status, err, part)
			}
		}
	}
}

func TestScopeErrorNamesTheScopeToGrant(t *testing.T) {
	msg := (&ScopeError{Scope: Control}).Error()
	if !strings.Contains(msg, "control") || !strings.Contains(msg, "Connected assistants") {
		t.Errorf("message = %q", msg)
	}
}
