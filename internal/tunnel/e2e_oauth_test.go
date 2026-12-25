package tunnel_test

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/httpapi"
)

// publicTunnel is the daemon's tunnel manager as the API sees it, reporting the relay's address as
// the public URL that the OAuth documents and the MCP resource are built from.
type publicTunnel struct{ url string }

func (p publicTunnel) Status(context.Context) httpapi.TunnelStatus {
	return httpapi.TunnelStatus{Enabled: true, State: "connected", PublicURL: p.url}
}
func (publicTunnel) Apply(context.Context, bool, string) error { return nil }

// assistantClient drives the daemon the way a hosted assistant does: only through the relay.
type assistantClient struct {
	t     *testing.T
	relay string
}

func (a assistantClient) json(method, path string, body any, hdr ...string) (*http.Response, []byte) {
	a.t.Helper()
	var rd *strings.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = strings.NewReader(string(b))
	} else {
		rd = strings.NewReader("")
	}
	hdr = append([]string{"Content-Type", "application/json", "Accept", "application/json, text/event-stream"}, hdr...)
	return do(a.t, method, a.relay+path, "", "", rd, hdr...)
}

// mcp posts one JSON-RPC call to /assistant/mcp with a bearer token and returns the status and result.
func (a assistantClient) mcp(token, method string, params any) (int, json.RawMessage) {
	a.t.Helper()
	resp, b := a.json("POST", "/assistant/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params},
		"Authorization", "Bearer "+token)
	var out struct {
		Result json.RawMessage
		Error  *struct{ Message string }
	}
	if resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal(b, &out); err != nil || out.Error != nil {
			a.t.Fatalf("%s answered %s (%v)", method, b, err)
		}
	}
	return resp.StatusCode, out.Result
}

// tool runs tools/call and returns the structured result.
func (a assistantClient) tool(token, name string, args any) map[string]any {
	a.t.Helper()
	status, res := a.mcp(token, "tools/call", map[string]any{"name": name, "arguments": args})
	var out struct {
		IsError           bool           `json:"isError"`
		StructuredContent map[string]any `json:"structuredContent"`
		Content           []struct{ Text string }
	}
	if status != http.StatusOK || json.Unmarshal(res, &out) != nil || out.IsError {
		a.t.Fatalf("tools/call %s = %d %s", name, status, res)
	}
	return out.StructuredContent
}

type tokenPair struct {
	Access  string `json:"access_token"`
	Refresh string `json:"refresh_token"`
	Scope   string `json:"scope"`
}

func (a assistantClient) token(form url.Values) (int, tokenPair, string) {
	a.t.Helper()
	resp, b := do(a.t, "POST", a.relay+"/oauth/token", "", "", strings.NewReader(form.Encode()),
		"Content-Type", "application/x-www-form-urlencoded")
	var p tokenPair
	json.Unmarshal(b, &p)
	var e struct{ Error string }
	json.Unmarshal(b, &e)
	return resp.StatusCode, p, e.Error
}

// A hosted assistant connects through the relay and tunnel from nothing: it finds the authorization
// server, registers, is allowed by the signed-in user with PKCE, trades the code for tokens, uses the
// MCP tools, rotates its refresh token and, once the user revokes it, is refused everywhere.
func TestAssistantConnectsThroughRelayAndIsRevoked(t *testing.T) {
	r := startRelay(t, "127.0.0.1:0")
	d := newDaemonWith(t, func(deps *httpapi.Deps) { deps.Tunnel = publicTunnel{r.url()} })
	startClient(t, r.url(), secret, d.handler)
	connected(t, r.url())
	a := assistantClient{t, r.url()}
	mcpURL := r.url() + "/assistant/mcp"

	// no token: the 401 points at the protected-resource document
	resp, _ := a.json("POST", "/assistant/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize"})
	if got := resp.Header.Get("WWW-Authenticate"); resp.StatusCode != 401 || !strings.Contains(got, r.url()+"/.well-known/oauth-protected-resource/assistant/mcp") {
		t.Fatalf("anonymous MCP = %d, WWW-Authenticate %q", resp.StatusCode, got)
	}
	var prm struct {
		Resource             string
		AuthorizationServers []string `json:"authorization_servers"`
	}
	_, b := a.json("GET", "/.well-known/oauth-protected-resource/assistant/mcp", nil)
	json.Unmarshal(b, &prm)
	if prm.Resource != mcpURL || !slices.Equal(prm.AuthorizationServers, []string{r.url()}) {
		t.Fatalf("protected resource = %s", b)
	}
	var meta struct {
		Registration string `json:"registration_endpoint"`
		Authorize    string `json:"authorization_endpoint"`
		Token        string `json:"token_endpoint"`
	}
	_, b = a.json("GET", "/.well-known/oauth-authorization-server", nil)
	json.Unmarshal(b, &meta)
	if meta.Registration != r.url()+"/oauth/register" || meta.Token != r.url()+"/oauth/token" || meta.Authorize != r.url()+"/oauth/authorize" {
		t.Fatalf("authorization server metadata = %s", b)
	}

	// dynamic client registration
	const redirect = "http://127.0.0.1:33418/callback"
	resp, b = a.json("POST", "/oauth/register", map[string]any{"redirect_uris": []string{redirect}, "client_name": "E2E assistant",
		"token_endpoint_auth_method": "none", "grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"}})
	var reg struct {
		ClientID string `json:"client_id"`
	}
	json.Unmarshal(b, &reg)
	if resp.StatusCode != http.StatusCreated || reg.ClientID == "" {
		t.Fatalf("register = %d %s", resp.StatusCode, b)
	}

	// authorize: the user signs in on the board and allows it; PKCE binds the code to this client
	verifierBytes := make([]byte, 32)
	rand.Read(verifierBytes)
	verifier := base64.RawURLEncoding.EncodeToString(verifierBytes)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	authz := map[string]any{"client_id": reg.ClientID, "redirect_uri": redirect, "response_type": "code",
		"code_challenge": challenge, "code_challenge_method": "S256", "resource": mcpURL, "state": "xyz",
		"allow": true, "scopes": []string{"read", "write"}}

	resp, b = a.json("POST", "/oauth/authorize/decision", authz, "Origin", r.url())
	if resp.StatusCode != 401 {
		t.Fatalf("decision without a login = %d %s, want 401", resp.StatusCode, b)
	}
	cookie := login(t, r.url())
	resp, b = do(t, "POST", r.url()+"/oauth/authorize/decision", "", cookie, strings.NewReader(mustJSON(authz)),
		"Content-Type", "application/json", "Origin", r.url())
	var decision struct{ Redirect string }
	json.Unmarshal(b, &decision)
	back, err := url.Parse(decision.Redirect)
	if resp.StatusCode != 200 || err != nil || back.Query().Get("code") == "" || back.Query().Get("state") != "xyz" ||
		!strings.HasPrefix(decision.Redirect, redirect) {
		t.Fatalf("decision = %d %s", resp.StatusCode, b)
	}
	code := back.Query().Get("code")

	status, pair, e := a.token(url.Values{"grant_type": {"authorization_code"}, "client_id": {reg.ClientID}, "code": {code},
		"redirect_uri": {redirect}, "code_verifier": {verifier}})
	if status != 200 || pair.Access == "" || pair.Refresh == "" || e != "" {
		t.Fatalf("token exchange = %d %q", status, e)
	}

	// the assistant uses the MCP endpoint
	if status, res := a.mcp(pair.Access, "initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]string{"name": "e2e", "version": "1"}}); status != 200 || !strings.Contains(string(res), "protocolVersion") {
		t.Fatalf("initialize = %d %s", status, res)
	}
	_, res := a.mcp(pair.Access, "tools/list", map[string]any{})
	var listed struct{ Tools []struct{ Name string } }
	json.Unmarshal(res, &listed)
	names := make([]string, 0, len(listed.Tools))
	for _, tl := range listed.Tools {
		names = append(names, tl.Name)
	}
	for _, want := range []string{"swarm_items_list", "swarm_item_create"} {
		if !slices.Contains(names, want) {
			t.Fatalf("tools/list = %v, missing %s", names, want)
		}
	}
	made := a.tool(pair.Access, "swarm_item_create", map[string]any{"type": "chore", "title": "Made through the relay"})
	key, _ := made["key"].(string)
	if key == "" {
		t.Fatalf("swarm_item_create = %v, want an item key", made)
	}
	if rows := itemKeys(a.tool(pair.Access, "swarm_items_list", map[string]any{})); !slices.Contains(rows, key) {
		t.Fatalf("swarm_items_list = %v, missing the item just created (%s)", rows, key)
	}

	// refresh rotation: a new pair, and the new access token works
	status, next, e := a.token(url.Values{"grant_type": {"refresh_token"}, "client_id": {reg.ClientID}, "refresh_token": {pair.Refresh}})
	if status != 200 || next.Access == "" || next.Refresh == "" || next.Refresh == pair.Refresh || next.Access == pair.Access {
		t.Fatalf("refresh = %d %q, want a rotated pair", status, e)
	}
	if status, _ := a.mcp(next.Access, "tools/list", map[string]any{}); status != 200 {
		t.Fatalf("rotated access token = %d, want 200", status)
	}

	// the user revokes it from the board: every token stops working
	resp, b = do(t, "GET", r.url()+"/api/auth/grants", "", cookie, nil)
	var listedGrants struct {
		Grants []struct {
			ID         string
			ClientName string `json:"client_name"`
		}
	}
	json.Unmarshal(b, &listedGrants)
	grants := listedGrants.Grants
	if len(grants) != 1 || grants[0].ClientName != "E2E assistant" {
		t.Fatalf("grants = %d %s, want the one connected assistant", resp.StatusCode, b)
	}
	if resp, b := do(t, "DELETE", r.url()+"/api/auth/grants/"+grants[0].ID, "", cookie, nil, "Origin", r.url()); resp.StatusCode != 204 {
		t.Fatalf("revoke = %d %s", resp.StatusCode, b)
	}
	if status, _ := a.mcp(next.Access, "tools/list", map[string]any{}); status != 401 {
		t.Errorf("MCP with a revoked grant's access token = %d, want 401", status)
	}
	if status, _, e := a.token(url.Values{"grant_type": {"refresh_token"}, "client_id": {reg.ClientID}, "refresh_token": {next.Refresh}}); status != 400 || e != "invalid_grant" {
		t.Errorf("refresh after revoke = %d %q, want 400 invalid_grant", status, e)
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// itemKeys is the keys in a swarm_items_list result.
func itemKeys(out map[string]any) []string {
	var keys []string
	rows, _ := out["items"].([]any)
	for _, row := range rows {
		if m, ok := row.(map[string]any); ok {
			if k, ok := m["key"].(string); ok {
				keys = append(keys, k)
			}
		}
	}
	return keys
}
