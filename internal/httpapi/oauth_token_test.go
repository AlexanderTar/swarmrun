package httpapi

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/oauth"
)

const testVerifier = "a-verifier-of-reasonable-length-0123456789-x"

type tokenEnv struct {
	*env
	now    *time.Time
	client oauth.Client
	cookie *http.Cookie
}

// tokenSetup is a server with a movable clock and one registered client.
func tokenSetup(t *testing.T) *tokenEnv {
	t.Helper()
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	e := oauthEnv(t, true, func(d *Deps) { d.Now = func() time.Time { return now } })
	c := newClient(t, e, "Claude", claudeCB, "http://127.0.0.1/cb")
	return &tokenEnv{env: e, now: &now, client: c, cookie: signedIn(t, e, OriginTunnel)}
}

// code runs the sign-in decision for the registered client and returns the code it was given.
func (e *tokenEnv) code(t *testing.T, redirect string, scopes ...string) string {
	t.Helper()
	u := redirectOf(t, decide(e.env, e.cookie, decisionBody(e.client, redirect, true, scopes)))
	code := u.Query().Get("code")
	if code == "" {
		t.Fatalf("no code in %s", u)
	}
	return code
}

func (e *tokenEnv) post(ip string, form url.Values) *httptest.ResponseRecorder {
	r := asRemote(OriginTunnel, "POST", "/oauth/token", form.Encode())
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("X-Forwarded-For", ip)
	return e.serve(r)
}

func (e *tokenEnv) exchange(code string, kv ...string) *httptest.ResponseRecorder {
	f := url.Values{"grant_type": {"authorization_code"}, "client_id": {e.client.ID}, "code": {code},
		"redirect_uri": {claudeCB}, "code_verifier": {testVerifier}}
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] == "" {
			f.Del(kv[i])
		} else {
			f.Set(kv[i], kv[i+1])
		}
	}
	return e.post("203.0.113.10", f)
}

func (e *tokenEnv) refresh(refreshToken string, kv ...string) *httptest.ResponseRecorder {
	f := url.Values{"grant_type": {"refresh_token"}, "client_id": {e.client.ID}, "refresh_token": {refreshToken}}
	for i := 0; i+1 < len(kv); i += 2 {
		f.Set(kv[i], kv[i+1])
	}
	return e.post("203.0.113.10", f)
}

type tokenResp struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
	Scope        string `json:"scope"`
}

func wantTokens(t *testing.T, rec *httptest.ResponseRecorder) tokenResp {
	t.Helper()
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("Pragma") != "no-cache" ||
		!strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("token = %d %s %v", rec.Code, rec.Body, rec.Header())
	}
	got := decode[tokenResp](t, rec.Body.Bytes())
	if got.AccessToken == "" || got.RefreshToken == "" || got.TokenType != "Bearer" {
		t.Fatalf("token response lacks tokens: type %q, access %v, refresh %v", got.TokenType, got.AccessToken != "", got.RefreshToken != "")
	}
	return got
}

func (e *tokenEnv) authenticates(access string) bool {
	_, ok := e.s.Grants.Authenticate(bg, access)
	return ok
}

func TestTokenExchangesACodeWithPKCEAndRecordsWhereTheUserWent(t *testing.T) {
	e := tokenSetup(t)
	got := wantTokens(t, e.exchange(e.code(t, claudeCB, "read", "write")))
	if got.ExpiresIn != 3600 || got.Scope != "read write" {
		t.Errorf("expires_in %d, scope %q; want 3600, \"read write\"", got.ExpiresIn, got.Scope)
	}
	p, ok := e.s.Grants.Authenticate(bg, got.AccessToken)
	if !ok || p.ClientName != "Claude" || strings.Join(p.Scopes, " ") != "read write" {
		t.Fatalf("access token = %+v, %v", p, ok)
	}
	if e.authenticates(got.RefreshToken) {
		t.Error("the refresh token worked as an access token")
	}
	if gs := liveGrants(t, e.env); len(gs) != 1 || gs[0].LastRedirectHost != "claude.ai" {
		t.Fatalf("grants = %+v, want last redirect host claude.ai", gs)
	}

	// a loopback app comes back on the port it chose; the host is recorded as localhost
	port := "http://127.0.0.1:53211/cb"
	wantTokens(t, e.exchange(e.code(t, port), "redirect_uri", port))
	if gs := liveGrants(t, e.env); len(gs) != 2 || gs[1].LastRedirectHost != "localhost" {
		t.Fatalf("grants = %+v, want last redirect host localhost", gs)
	}
	*e.now = e.now.Add(time.Hour + time.Second)
	if e.authenticates(got.AccessToken) {
		t.Error("the access token outlived its hour")
	}
}

func TestTokenRefusesABadExchange(t *testing.T) {
	e := tokenSetup(t)
	other := newClient(t, e.env, "Other", claudeCB)
	cases := []struct {
		name   string
		mutate func() []string
		status int
		code   string
	}{
		{"wrong verifier", func() []string { return []string{"code_verifier", testVerifier + "x"} }, 400, "invalid_grant"},
		{"no verifier", func() []string { return []string{"code_verifier", ""} }, 400, "invalid_grant"},
		{"wrong redirect_uri", func() []string { return []string{"redirect_uri", "https://evil.example/cb"} }, 400, "invalid_grant"},
		{"no redirect_uri", func() []string { return []string{"redirect_uri", ""} }, 400, "invalid_grant"},
		{"another client's code", func() []string { return []string{"client_id", other.ID} }, 400, "invalid_grant"},
		{"unregistered client", func() []string { return []string{"client_id", "cli_nope"} }, 400, "invalid_client"},
		{"no client", func() []string { return []string{"client_id", ""} }, 400, "invalid_request"},
		{"no code", func() []string { return []string{"code", ""} }, 400, "invalid_request"},
		{"made-up code", func() []string { return []string{"code", "swc_made-up"} }, 400, "invalid_grant"},
		{"no grant_type", func() []string { return []string{"grant_type", ""} }, 400, "invalid_request"},
		{"password grant", func() []string { return []string{"grant_type", "password"} }, 400, "unsupported_grant_type"},
	}
	for i, tc := range cases {
		code := e.code(t, claudeCB)
		kv := tc.mutate()
		f := url.Values{"grant_type": {"authorization_code"}, "client_id": {e.client.ID}, "code": {code}, "redirect_uri": {claudeCB}, "code_verifier": {testVerifier}}
		for j := 0; j+1 < len(kv); j += 2 {
			if kv[j+1] == "" {
				f.Del(kv[j])
			} else {
				f.Set(kv[j], kv[j+1])
			}
		}
		wantOAuthErr(t, e.post("198.51.100."+strconv.Itoa(i), f), tc.status, tc.code) // a fresh IP each, so the rate limit stays out of it
		if t.Failed() {
			t.Fatalf("case %q", tc.name)
		}
	}
	// the body must be a form, as RFC 6749 says
	r := asRemote(OriginTunnel, "POST", "/oauth/token", `{"grant_type":"authorization_code"}`)
	wantOAuthErr(t, e.serve(r), 400, "invalid_request")
}

func TestTokenCodeLivesSixtySecondsAndFailsOnce(t *testing.T) {
	e := tokenSetup(t)
	code := e.code(t, claudeCB)
	*e.now = e.now.Add(oauth.CodeTTL + time.Second)
	wantOAuthErr(t, e.exchange(code), 400, "invalid_grant")

	// one wrong guess burns the code: the right verifier no longer works
	*e.now = e.now.Add(time.Hour)
	code = e.code(t, claudeCB)
	wantOAuthErr(t, e.exchange(code, "code_verifier", "not-the-verifier-0123456789-0123456789-xx"), 400, "invalid_grant")
	wantOAuthErr(t, e.exchange(code), 400, "invalid_grant")
}

func TestTokenCodeReplayRevokesWhatItIssued(t *testing.T) {
	e := tokenSetup(t)
	code := e.code(t, claudeCB)
	first := wantTokens(t, e.exchange(code))
	wantOAuthErr(t, e.exchange(code), 400, "invalid_grant")
	if e.authenticates(first.AccessToken) {
		t.Error("the access token of a replayed code still works")
	}
	wantOAuthErr(t, e.refresh(first.RefreshToken), 400, "invalid_grant")
	if gs := liveGrants(t, e.env); len(gs) != 0 {
		t.Errorf("grants = %+v, want the grant revoked", gs)
	}
}

func signedInPair(t *testing.T, e *tokenEnv) tokenResp {
	t.Helper()
	return wantTokens(t, e.exchange(e.code(t, claudeCB, "read", "write")))
}

func TestRefreshRotatesAndSlides(t *testing.T) {
	e := tokenSetup(t)
	a := signedInPair(t, e)
	b := wantTokens(t, e.refresh(a.RefreshToken))
	if b.AccessToken == a.AccessToken || b.RefreshToken == a.RefreshToken || b.ExpiresIn != 3600 || b.Scope != "read write" {
		t.Fatalf("rotation = %+v from %+v", b, a)
	}
	if !e.authenticates(b.AccessToken) {
		t.Error("the new access token doesn't work")
	}
	// each rotation starts another 30 days: 29 days, then 29 more, still signed in
	cur := b
	for range 2 {
		*e.now = e.now.Add(29 * 24 * time.Hour)
		cur = wantTokens(t, e.refresh(cur.RefreshToken))
	}
	if !e.authenticates(cur.AccessToken) {
		t.Error("sliding refresh lost the grant")
	}
	// but 30 days without one ends it
	*e.now = e.now.Add(30*24*time.Hour + time.Second)
	wantOAuthErr(t, e.refresh(cur.RefreshToken), 400, "invalid_grant")
}

func TestRefreshReplayWithinSixtySecondsGetsTheSamePair(t *testing.T) {
	e := tokenSetup(t)
	a := signedInPair(t, e)
	b := wantTokens(t, e.refresh(a.RefreshToken))
	*e.now = e.now.Add(59 * time.Second) // the client's retry after a tunnel 502
	again := wantTokens(t, e.refresh(a.RefreshToken))
	if again.AccessToken != b.AccessToken || again.RefreshToken != b.RefreshToken {
		t.Fatalf("replay = %+v, want the pair %+v", again, b)
	}
	if !e.authenticates(b.AccessToken) || len(liveGrants(t, e.env)) != 1 {
		t.Error("a replay inside the window must leave the grant alone")
	}
	wantTokens(t, e.refresh(b.RefreshToken)) // and the new pair carries on
}

func TestRefreshReplayAfterARestartFailsWithoutRevoking(t *testing.T) {
	e := tokenSetup(t)
	a := signedInPair(t, e)
	b := wantTokens(t, e.refresh(a.RefreshToken))
	// the grace cache lives in memory only: a new store over the same database is a restarted daemon
	e.s.Grants = oauth.New(e.s.DB, func() time.Time { return *e.now })
	*e.now = e.now.Add(10 * time.Second)
	wantOAuthErr(t, e.refresh(a.RefreshToken), 400, "invalid_grant")
	if !e.authenticates(b.AccessToken) || len(liveGrants(t, e.env)) != 1 {
		t.Fatal("a replay inside the window revoked the grant")
	}
	wantTokens(t, e.refresh(b.RefreshToken))
}

func TestRefreshReuseAfterTheWindowRevokesTheGrant(t *testing.T) {
	e := tokenSetup(t)
	a := signedInPair(t, e)
	b := wantTokens(t, e.refresh(a.RefreshToken))
	*e.now = e.now.Add(61 * time.Second)
	wantOAuthErr(t, e.refresh(a.RefreshToken), 400, "invalid_grant")
	if e.authenticates(b.AccessToken) {
		t.Error("the access token survived the reuse")
	}
	wantOAuthErr(t, e.refresh(b.RefreshToken), 400, "invalid_grant")
	if gs := liveGrants(t, e.env); len(gs) != 0 {
		t.Errorf("grants = %+v, want the grant revoked", gs)
	}
}

func TestRefreshRefusesWhatIsNotAFreshRefreshToken(t *testing.T) {
	e := tokenSetup(t)
	other := newClient(t, e.env, "Other", claudeCB)
	a := signedInPair(t, e)
	wantOAuthErr(t, e.refresh("swr_made-up"), 400, "invalid_grant")
	wantOAuthErr(t, e.refresh(a.AccessToken), 400, "invalid_grant")
	wantOAuthErr(t, e.refresh(""), 400, "invalid_request")
	wantOAuthErr(t, e.refresh(a.RefreshToken, "client_id", "cli_nope"), 400, "invalid_client")
	// another client can't spend it, and trying doesn't rotate or revoke it
	wantOAuthErr(t, e.refresh(a.RefreshToken, "client_id", other.ID), 400, "invalid_grant")
	if !e.authenticates(a.AccessToken) {
		t.Fatal("another client's attempt revoked the grant")
	}
	wantTokens(t, e.refresh(a.RefreshToken))
}

func TestTokenFailuresAreRateLimitedPerClientIP(t *testing.T) {
	e := tokenSetup(t)
	bad := url.Values{"grant_type": {"refresh_token"}, "client_id": {e.client.ID}, "refresh_token": {"swr_nope"}}
	for i := range 5 {
		wantOAuthErr(t, e.post("203.0.113.50", bad), 400, "invalid_grant")
		if t.Failed() {
			t.Fatalf("attempt %d", i+1)
		}
	}
	rec := e.post("203.0.113.50", bad)
	wantOAuthErr(t, rec, 429, "rate_limited")
	if secs, err := strconv.Atoi(rec.Header().Get("Retry-After")); err != nil || secs <= 0 {
		t.Errorf("Retry-After = %q", rec.Header().Get("Retry-After"))
	}
	// even a good request from that IP waits
	a := signedInPair(t, e) // from another IP
	good := url.Values{"grant_type": {"refresh_token"}, "client_id": {e.client.ID}, "refresh_token": {a.RefreshToken}}
	wantOAuthErr(t, e.post("203.0.113.50", good), 429, "rate_limited")
	// 40 other IPs failing once each lock nobody
	for i := range 40 {
		e.post("198.51.100."+strconv.Itoa(i), bad)
	}
	wantTokens(t, e.post("203.0.113.99", good))
	if ok, _ := e.s.limiter.Allow("203.0.113.50"); !ok {
		t.Error("token failures locked the password login")
	}
	*e.now = e.now.Add(16 * time.Minute)
	wantOAuthErr(t, e.post("203.0.113.50", bad), 400, "invalid_grant")
}
