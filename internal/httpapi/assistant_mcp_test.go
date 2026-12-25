package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/oauth"
)

const (
	mcpInitialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`
	mcpPointer    = `Bearer resource_metadata="` + tunnelPublic + `/.well-known/oauth-protected-resource/assistant/mcp"`
)

// mcpReq is a JSON-RPC POST to /assistant/mcp from origin; ip is the client the relay reports.
func mcpReq(origin Origin, ip, token, body string) *http.Request {
	var r *http.Request
	if origin == OriginLocal {
		r = httptest.NewRequest("POST", "/assistant/mcp", strings.NewReader(body))
		r.RemoteAddr, r.Host = "127.0.0.1:5000", "127.0.0.1"
	} else {
		r = asRemote(origin, "POST", "/assistant/mcp", body)
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	if ip != "" {
		r.Header.Set("X-Forwarded-For", ip)
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	return r
}

// assistantTokens issues an OAuth access token and a PAT, both holding scopes.
func assistantTokens(t *testing.T, e *env, scopes ...string) (access, pat string) {
	t.Helper()
	c := newClient(t, e, "Claude", claudeCB)
	g, err := e.s.Grants.CreateGrant(bg, c.ID, "", scopes)
	if err != nil {
		t.Fatal(err)
	}
	if access, _, err = e.s.Grants.IssueToken(bg, g.ID, oauth.KindAccess, oauth.AccessTTL); err != nil {
		t.Fatal(err)
	}
	if _, pat, err = e.s.Grants.CreatePAT(bg, "script", scopes, 24*time.Hour); err != nil {
		t.Fatal(err)
	}
	return access, pat
}

func wantMCPPointer(t *testing.T, rec *httptest.ResponseRecorder, what string) {
	t.Helper()
	if rec.Code != http.StatusUnauthorized || rec.Header().Get("WWW-Authenticate") != mcpPointer {
		t.Errorf("%s = %d, WWW-Authenticate %q; want 401 with %q", what, rec.Code, rec.Header().Get("WWW-Authenticate"), mcpPointer)
	}
}

func TestAssistantMCPAcceptsAccessTokensAndPATs(t *testing.T) {
	e := oauthEnv(t, true)
	access, pat := assistantTokens(t, e, "read")
	for _, c := range []struct {
		what   string
		origin Origin
		token  string
	}{{"access token over the tunnel", OriginTunnel, access}, {"PAT over the tunnel", OriginTunnel, pat}, {"PAT from this Mac", OriginLocal, pat}} {
		rec := e.serve(mcpReq(c.origin, "", c.token, mcpInitialize))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"protocolVersion"`) {
			t.Errorf("%s = %d %s, want an initialize result", c.what, rec.Code, rec.Body)
		}
	}
}

func TestAssistantMCPRefusesEveryOtherCredential(t *testing.T) {
	e, seed := newRuntimeServerWith(t, func(d *Deps) {
		d.Tunnel = &fakeTunnel{st: TunnelStatus{Enabled: true, State: "connected", URL: "wss://r.example", PublicURL: tunnelPublic}}
		d.HasCredentials = func(context.Context) bool { return true }
	})
	access, _ := assistantTokens(t, e.env, "read")
	g, _ := e.s.Grants.CreateGrant(bg, "", "", []string{"read"})
	refresh, _, _ := e.s.Grants.IssueToken(bg, g.ID, oauth.KindRefresh, oauth.RefreshTTL)
	cookie := signedIn(t, e.env, OriginTunnel)
	rev, _ := e.s.Grants.CreateGrant(bg, "", "", []string{"read"})
	revoked, _, _ := e.s.Grants.IssueToken(bg, rev.ID, oauth.KindAccess, oauth.AccessTTL)
	if _, err := e.s.Grants.RevokeGrant(bg, rev.ID); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ what, token string }{
		{"the daemon token", e.Token},
		{"an agent session token", seed.SessionToken},
		{"a refresh token", refresh},
		{"a revoked access token", revoked},
		{"a made-up token", "swa_" + strings.Repeat("a", 43)},
		{"no token", ""},
	} {
		wantMCPPointer(t, e.serve(mcpReq(OriginTunnel, "", c.token, mcpInitialize)), c.what)
	}
	// the daemon token is no better from this Mac
	wantMCPPointer(t, e.serve(mcpReq(OriginLocal, "", e.Token, mcpInitialize)), "the daemon token from this Mac")
	// a board session cookie, with the same-origin header a browser sends, is not a credential here
	r := mcpReq(OriginTunnel, "", "", mcpInitialize)
	r.AddCookie(cookie)
	wantMCPPointer(t, e.serve(r), "a board cookie")
	// the route reads no cookie, so a cookie without an Origin header is a plain 401, not a CSRF 403
	r = mcpReq(OriginTunnel, "", "", mcpInitialize)
	r.Header.Del("Origin")
	r.AddCookie(cookie)
	wantMCPPointer(t, e.serve(r), "a board cookie without an Origin header")
	// the access token still works: nothing above spent it
	if rec := e.serve(mcpReq(OriginTunnel, "", access, mcpInitialize)); rec.Code != http.StatusOK {
		t.Errorf("valid access token after the refusals = %d", rec.Code)
	}
}

func TestAssistantMCPTokensAreNotBoardCredentials(t *testing.T) {
	e := oauthEnv(t, true)
	access, pat := assistantTokens(t, e, "read", "write", "control", "approve", "admin")
	for _, tok := range []string{access, pat} {
		r := asRemote(OriginTunnel, "GET", "/api/items", "")
		r.Header.Set("Authorization", "Bearer "+tok)
		if rec := e.serve(r); rec.Code != http.StatusUnauthorized {
			t.Errorf("GET /api/items with an assistant token = %d, want 401", rec.Code)
		}
	}
}

func TestAssistantMCPAnswersLanNotFoundAndSetupRequiredAsJSON(t *testing.T) {
	e := oauthEnv(t, true)
	_, pat := assistantTokens(t, e, "read")
	wantOAuthErr(t, e.serve(mcpReq(OriginLAN, "", pat, mcpInitialize)), http.StatusNotFound, "not_found")

	fresh := oauthEnv(t, false)
	wantOAuthErr(t, fresh.serve(mcpReq(OriginTunnel, "", "", mcpInitialize)), http.StatusServiceUnavailable, "setup_required")
	// this Mac can still reach it before a login exists
	_, pat = assistantTokens(t, fresh, "read")
	if rec := fresh.serve(mcpReq(OriginLocal, "", pat, mcpInitialize)); rec.Code != http.StatusOK {
		t.Errorf("local call before a login = %d, want 200", rec.Code)
	}
}

func TestAssistantMCPCapsTheBodyAtFourMiB(t *testing.T) {
	e := oauthEnv(t, true)
	_, pat := assistantTokens(t, e, "read")
	pad := func(n int) string {
		return `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"` +
			strings.Repeat("a", n) + `","version":"1"}}}`
	}
	if rec := e.serve(mcpReq(OriginTunnel, "", pat, pad(1<<20))); rec.Code != http.StatusOK {
		t.Errorf("a 1 MiB body = %d, want 200", rec.Code)
	}
	if rec := e.serve(mcpReq(OriginTunnel, "", pat, pad(4<<20))); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("a body over 4 MiB = %d, want 413", rec.Code)
	}
}

func TestAssistantMCPLimitsFailedBearerChecksPerClientIP(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	e := oauthEnv(t, true, func(d *Deps) { d.Now = func() time.Time { return now } })
	_, pat := assistantTokens(t, e, "read")
	bad := "swpat_" + strings.Repeat("b", 43)
	for i := range 5 {
		if rec := e.serve(mcpReq(OriginTunnel, "203.0.113.7", bad, mcpInitialize)); rec.Code != http.StatusUnauthorized {
			t.Fatalf("failure %d = %d, want 401", i+1, rec.Code)
		}
	}
	rec := e.serve(mcpReq(OriginTunnel, "203.0.113.7", bad, mcpInitialize))
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Errorf("6th failure from the same IP = %d (Retry-After %q), want 429 with Retry-After", rec.Code, rec.Header().Get("Retry-After"))
	}
	// even a good token is held back from the blocked IP, while others are untouched: no global lock
	if rec := e.serve(mcpReq(OriginTunnel, "203.0.113.7", pat, mcpInitialize)); rec.Code != http.StatusTooManyRequests {
		t.Errorf("valid token from the blocked IP = %d, want 429", rec.Code)
	}
	if rec := e.serve(mcpReq(OriginTunnel, "198.51.100.9", pat, mcpInitialize)); rec.Code != http.StatusOK {
		t.Errorf("valid token from another IP = %d, want 200", rec.Code)
	}
	if rec := e.serve(mcpReq(OriginTunnel, "198.51.100.9", bad, mcpInitialize)); rec.Code != http.StatusUnauthorized {
		t.Errorf("one failure from another IP = %d, want 401", rec.Code)
	}
	// a client that sends no token at all is just discovering the resource: not a failed check
	for range 8 {
		wantMCPPointer(t, e.serve(mcpReq(OriginTunnel, "192.0.2.50", "", mcpInitialize)), "a tokenless probe")
	}
	// the block lifts once the window passes
	now = now.Add(16 * time.Minute)
	if rec := e.serve(mcpReq(OriginTunnel, "203.0.113.7", pat, mcpInitialize)); rec.Code != http.StatusOK {
		t.Errorf("after the window = %d, want 200", rec.Code)
	}
}
