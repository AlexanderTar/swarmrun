package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/assistant"
	"github.com/AlexanderTar/swarmrun/internal/items"
)

type toolOut struct {
	IsError bool
	Text    string
	Meta    map[string]any // structuredContent
}

// callTool runs one tools/call over the tunnel with a PAT and returns what the assistant sees.
func callTool(t *testing.T, e *env, token, tool string, args any) toolOut {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": args}})
	rec := e.serve(mcpReq(OriginTunnel, "", token, string(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("tools/call %s = %d %s", tool, rec.Code, rec.Body)
	}
	var resp struct {
		Result struct {
			Content []struct{ Type, Text string }
			IsError bool           `json:"isError"`
			Meta    map[string]any `json:"structuredContent"`
		}
		Error *struct{ Message string }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || resp.Error != nil || len(resp.Result.Content) == 0 {
		t.Fatalf("tools/call %s answered %s (%v)", tool, rec.Body, err)
	}
	return toolOut{IsError: resp.Result.IsError, Text: resp.Result.Content[0].Text, Meta: resp.Result.Meta}
}

// apiCall is swarm_api; the answer's text is "HTTP <status>", a newline, then the body.
func apiCall(t *testing.T, e *env, token, method, path string, extra map[string]any) (toolOut, int, string) {
	t.Helper()
	args := map[string]any{"method": method, "path": path}
	for k, v := range extra {
		args[k] = v
	}
	out := callTool(t, e, token, "swarm_api", args)
	head, body, _ := strings.Cut(out.Text, "\n")
	var status int
	fmt.Sscanf(head, "HTTP %d", &status)
	return out, status, body
}

func grantWith(t *testing.T, e *env, scopes ...string) (grantID, token string) {
	t.Helper()
	g, tok, err := e.s.Grants.CreatePAT(bg, "muse", scopes, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return g.ID, tok
}

func TestAssistantToolsAreListed(t *testing.T) {
	e := oauthEnv(t, true)
	_, tok := grantWith(t, e, "read")
	rec := e.serve(mcpReq(OriginTunnel, "", tok, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	var resp struct {
		Result struct{ Tools []struct{ Name string } }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("tools/list = %d %s", rec.Code, rec.Body)
	}
	var names []string
	for _, tl := range resp.Result.Tools {
		names = append(names, tl.Name)
	}
	for _, want := range []string{"swarm_api", "swarm_api_routes"} {
		if !slices.Contains(names, want) {
			t.Errorf("tools = %v, missing %s", names, want)
		}
	}
}

func TestSwarmAPIReadsAndWritesWithinTheGrantsScopes(t *testing.T) {
	e := oauthEnv(t, true)
	_, readOnly := grantWith(t, e, "read")
	_, writer := grantWith(t, e, "read", "write")

	out, status, body := apiCall(t, e, writer, "POST", "/api/items", map[string]any{"body": map[string]any{"type": "chore", "title": "From the assistant"}})
	if out.IsError || status != http.StatusCreated || !strings.Contains(body, "From the assistant") {
		t.Fatalf("create = %+v status %d body %s", out, status, body)
	}
	var created struct{ Key string }
	if err := json.Unmarshal([]byte(body), &created); err != nil || created.Key == "" {
		t.Fatalf("created item: %v in %s", err, body)
	}
	out, status, body = apiCall(t, e, readOnly, "GET", "/api/items/"+created.Key, nil)
	if out.IsError || status != http.StatusOK || !strings.Contains(body, "From the assistant") {
		t.Fatalf("read = %+v status %d body %s", out, status, body)
	}
	// query values reach the handler: an epic filter leaves the chore out
	if _, err := e.items.Create(bg, items.CreateInput{Type: items.Epic, Title: "An epic"}, items.User("board")); err != nil {
		t.Fatal(err)
	}
	_, _, body = apiCall(t, e, readOnly, "GET", "/api/items", map[string]any{"query": map[string]any{"type": "epic"}})
	if !strings.Contains(body, "An epic") || strings.Contains(body, "From the assistant") {
		t.Errorf("type=epic returned %s", body)
	}

	// scope missing: an error result that names the scope, and nothing was written
	out, _, _ = apiCall(t, e, readOnly, "POST", "/api/items", map[string]any{"body": map[string]any{"type": "chore", "title": "Sneaky"}})
	if !out.IsError || !strings.Contains(out.Text, "write") {
		t.Errorf("read-only write = %+v, want an error naming write", out)
	}
	if _, body := e.api("GET", "/api/items?q=Sneaky", nil); strings.Contains(string(body), "Sneaky") {
		t.Errorf("the refused create still wrote an item: %s", body)
	}
	// a handler's own failure is an error result too, with its status
	out, status, _ = apiCall(t, e, readOnly, "GET", "/api/items/NOPE-1", nil)
	if !out.IsError || status != http.StatusNotFound {
		t.Errorf("missing item = %+v status %d, want an error with 404", out, status)
	}
}

func TestSwarmAPINarrowedGrantBitesOnTheNextCall(t *testing.T) {
	e := oauthEnv(t, true)
	id, tok := grantWith(t, e, "read", "write")
	if out, _, _ := apiCall(t, e, tok, "POST", "/api/items", map[string]any{"body": map[string]any{"type": "chore", "title": "One"}}); out.IsError {
		t.Fatalf("write before narrowing: %+v", out)
	}
	if err := e.s.Grants.UpdateScopes(bg, id, []string{"read"}); err != nil {
		t.Fatal(err)
	}
	if out, _, _ := apiCall(t, e, tok, "POST", "/api/items", map[string]any{"body": map[string]any{"type": "chore", "title": "Two"}}); !out.IsError || !strings.Contains(out.Text, "write") {
		t.Errorf("write after narrowing = %+v, want an error naming write", out)
	}
}

func TestSwarmAPICutsLongResponsesWithANote(t *testing.T) {
	e := oauthEnv(t, true)
	_, tok := grantWith(t, e, "read")
	for i := range 60 {
		if _, err := e.items.Create(bg, items.CreateInput{Type: items.Chore, Title: fmt.Sprintf("Long %d", i),
			Brief: strings.Repeat("x", items.MaxBrief)}, items.User("board")); err != nil {
			t.Fatal(err)
		}
	}
	_, full := e.api("GET", "/api/items", nil)
	if len(full) < 300<<10 {
		t.Fatalf("setup: the list is only %d bytes", len(full))
	}
	out, status, body := apiCall(t, e, tok, "GET", "/api/items", nil)
	if out.IsError || status != http.StatusOK || out.Meta["truncated"] != true {
		t.Fatalf("long list = %+v status %d, want ok and truncated", out.Meta, status)
	}
	if len(body) < 256<<10 || len(body) > 256<<10+1024 || len(body) >= len(full) {
		t.Errorf("body is %d bytes of %d, want 256 KB plus a short note", len(body), len(full))
	}
	if got := out.Meta["total_bytes"]; got != float64(len(full)) {
		t.Errorf("total_bytes = %v, want %d", got, len(full))
	}
	// a short answer is neither cut nor flagged
	out, _, _ = apiCall(t, e, tok, "GET", "/api/health", nil)
	if out.Meta["truncated"] == true {
		t.Errorf("a short answer was flagged truncated: %+v", out.Meta)
	}
}

func TestSwarmAPIWalksEveryNeverAndLocalOnlyRouteToUnknown(t *testing.T) {
	e := oauthEnv(t, true, func(d *Deps) { d.Dev = true })
	_, tok := grantWith(t, e, "read", "write", "control", "approve", "admin")
	unknown := func(what, method, path string) {
		t.Helper()
		out, _, _ := apiCall(t, e, tok, method, path, map[string]any{"body": map[string]any{}})
		if !out.IsError || out.Text != "Unknown API route." {
			t.Errorf("%s: %+v, want an error saying Unknown API route.", what, out.Text)
		}
	}
	walked := 0
	for _, rt := range e.s.routes {
		sc, _ := routeScope(rt)
		if sc != assistant.Never && !localOnlyRoute(rt) {
			continue
		}
		walked++
		unknown(rt.method+" "+rt.pattern, rt.method, concretePath(rt.pattern))
	}
	if walked < 30 {
		t.Fatalf("walked only %d never/local-only routes", walked)
	}
	// and paths that match no route at all, or live outside /api/
	for _, c := range []struct{ method, path string }{
		{"GET", "/api/nope"}, {"GET", "/api/events/"}, {"GET", "/oauth/token"}, {"POST", "/oauth/register"},
		{"GET", "/.well-known/oauth-authorization-server"}, {"POST", "/assistant/mcp"}, {"GET", "/"},
		{"GET", "/api/items/../bootstrap"}, {"HEAD", "/api/items"}, {"TRACE", "/api/items"},
	} {
		unknown(c.method+" "+c.path, c.method, c.path)
	}
}

func TestSwarmAPIRoutesListsWhatTheTokenMayCall(t *testing.T) {
	e := oauthEnv(t, true)
	type route struct{ Method, Path, Scope string }
	list := func(tok string) []route {
		out := callTool(t, e, tok, "swarm_api_routes", map[string]any{})
		raw, _ := json.Marshal(out.Meta["routes"])
		var rs []route
		if out.IsError || json.Unmarshal(raw, &rs) != nil || len(rs) == 0 {
			t.Fatalf("swarm_api_routes = %+v", out)
		}
		return rs
	}
	has := func(rs []route, method, path string) bool {
		return slices.ContainsFunc(rs, func(r route) bool { return r.Method == method && r.Path == path })
	}
	_, readOnly := grantWith(t, e, "read")
	rs := list(readOnly)
	if !has(rs, "GET", "/api/items") {
		t.Errorf("a read grant doesn't list GET /api/items: %v", rs)
	}
	for _, r := range rs {
		if r.Scope != "read" {
			t.Errorf("a read grant lists %v", r)
		}
	}
	_, all := grantWith(t, e, "read", "write", "control", "approve", "admin")
	rs = list(all)
	for _, want := range [][2]string{{"POST", "/api/items"}, {"POST", "/api/items/{key}/orchestrator"}, {"POST", "/api/requests/{id}/approve"}, {"PUT", "/api/settings"}} {
		if !has(rs, want[0], want[1]) {
			t.Errorf("a full grant doesn't list %v", want)
		}
	}
	for _, r := range rs {
		if r.Scope == "never" || strings.HasPrefix(r.Path, "/oauth") || strings.HasPrefix(r.Path, "/mcp") || strings.HasPrefix(r.Path, "/api/auth") ||
			r.Path == "/api/bootstrap" || r.Path == "/api/events" || strings.HasPrefix(r.Path, "/api/kb") || strings.HasPrefix(r.Path, "/api/bugs") {
			t.Errorf("a route no assistant may call is listed: %v", r)
		}
	}
}
