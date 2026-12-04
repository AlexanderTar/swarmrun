package httpapi

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/oauth"
)

const (
	claudeCB    = "https://claude.ai/api/mcp/auth_callback"
	mcpResource = tunnelPublic + "/assistant/mcp"
)

func s256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func newClient(t *testing.T, e *env, name string, uris ...string) oauth.Client {
	t.Helper()
	c, err := e.s.Grants.RegisterClient(bg, name, uris)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// authzParams is a valid authorization request of client c; kv pairs override or (with "") drop a parameter.
func authzParams(c oauth.Client, redirect string, kv ...string) url.Values {
	v := url.Values{"response_type": {"code"}, "client_id": {c.ID}, "redirect_uri": {redirect}, "state": {"st-1"},
		"code_challenge": {s256(testVerifier)}, "code_challenge_method": {"S256"}, "resource": {mcpResource}}
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] == "" {
			v.Del(kv[i])
		} else {
			v.Set(kv[i], kv[i+1])
		}
	}
	return v
}

type infoBody struct {
	ClientName   string   `json:"client_name"`
	RedirectHost string   `json:"redirect_host"`
	HostNote     string   `json:"redirect_host_note"`
	Scopes       []string `json:"scopes"`
}

func getInfo(e *env, origin Origin, q url.Values) *httptest.ResponseRecorder {
	return e.serve(remoteReq(origin, "GET", "/oauth/authorize/info?"+q.Encode(), ""))
}

func TestAuthorizeInfoGivesTheConsentScreenWhatItShows(t *testing.T) {
	e := oauthEnv(t, true)
	c := newClient(t, e, "Claude", claudeCB, "http://127.0.0.1/cb", "cursor://anysphere.cursor-mcp/oauth/callback")
	cases := []struct {
		redirect string
		want     infoBody
	}{
		{claudeCB, infoBody{"Claude", "claude.ai", "", []string{"read", "write", "control"}}},
		{"http://127.0.0.1:53211/cb", infoBody{"Claude", "localhost", "this-computer", []string{"read", "write", "control"}}},
		{"cursor://anysphere.cursor-mcp/oauth/callback", infoBody{"Claude", "cursor://", "your-device", []string{"read", "write", "control"}}},
	}
	for _, tc := range cases {
		rec := getInfo(e, OriginTunnel, authzParams(c, tc.redirect))
		if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s = %d %s %v", tc.redirect, rec.Code, rec.Body, rec.Header())
		}
		if got := decode[infoBody](t, rec.Body.Bytes()); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s = %+v, want %+v", tc.redirect, got, tc.want)
		}
	}
}

func TestAuthorizeInfoRefusesBadRequestsAndNeverRedirects(t *testing.T) {
	e := oauthEnv(t, true)
	c := newClient(t, e, "Claude", claudeCB, "http://localhost/cb")
	cases := []struct {
		name string
		q    url.Values
		code string
	}{
		{"unknown client", authzParams(c, claudeCB, "client_id", "cli_nope"), "invalid_client"},
		{"no client", authzParams(c, claudeCB, "client_id", ""), "invalid_client"},
		{"another redirect", authzParams(c, "https://evil.example/cb"), "invalid_redirect"},
		{"no redirect", authzParams(c, claudeCB, "redirect_uri", ""), "invalid_redirect"},
		{"loopback on another path", authzParams(c, "http://localhost:99/evil"), "invalid_redirect"},
		{"no PKCE", authzParams(c, claudeCB, "code_challenge", ""), "invalid_request"},
		{"plain PKCE", authzParams(c, claudeCB, "code_challenge_method", "plain"), "invalid_request"},
		{"no method", authzParams(c, claudeCB, "code_challenge_method", ""), "invalid_request"},
		{"no resource", authzParams(c, claudeCB, "resource", ""), "invalid_request"},
		{"another resource", authzParams(c, claudeCB, "resource", "https://other.example/mcp"), "invalid_request"},
		{"implicit flow", authzParams(c, claudeCB, "response_type", "token"), "invalid_request"},
	}
	for _, tc := range cases {
		rec := getInfo(e, OriginTunnel, tc.q)
		wantOAuthErr(t, rec, 400, tc.code)
		if loc := rec.Header().Get("Location"); loc != "" {
			t.Errorf("%s redirected to %q", tc.name, loc)
		}
		if t.Failed() {
			t.Fatalf("case %q", tc.name)
		}
	}
}

func TestAuthorizePageIsTheBoardAndRefusesFraming(t *testing.T) {
	e := oauthEnv(t, true)
	c := newClient(t, e, "Claude", claudeCB)
	for _, origin := range []Origin{OriginTunnel, OriginLocal} {
		path := "/oauth/authorize?" + authzParams(c, claudeCB).Encode()
		r := remoteReq(origin, "GET", path, "")
		if origin == OriginLocal {
			r = localReq("GET", path, nil)
		}
		rec := e.serve(r)
		if rec.Code != 200 || rec.Body.String() != "board" {
			t.Fatalf("%s page = %d %q", origin, rec.Code, rec.Body)
		}
		if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'none'") {
			t.Errorf("%s Content-Security-Policy = %q", origin, csp)
		}
		if got := rec.Header().Get("X-Frame-Options"); got != "DENY" {
			t.Errorf("%s X-Frame-Options = %q", origin, got)
		}
	}
}

func TestAuthorizeRoutesAreNotOnTheLANAndWaitForALogin(t *testing.T) {
	paths := []struct{ method, path string }{
		{"GET", "/oauth/authorize?client_id=x"}, {"GET", "/oauth/authorize/info?client_id=x"}, {"POST", "/oauth/authorize/decision"},
	}
	e := oauthEnv(t, true)
	for _, p := range paths {
		rec := e.serve(asRemote(OriginLAN, p.method, p.path, ""))
		wantOAuthErr(t, rec, 404, "not_found")
	}
	noLogin := oauthEnv(t, false)
	for _, p := range paths {
		rec := noLogin.serve(asRemote(OriginTunnel, p.method, p.path, ""))
		wantOAuthErr(t, rec, 503, "setup_required")
	}
}

// decisionBody is a decision of client c on the request authzParams builds.
func decisionBody(c oauth.Client, redirect string, allow bool, scopes []string, kv ...string) string {
	b := map[string]any{"allow": allow, "scopes": scopes}
	for k, v := range authzParams(c, redirect, kv...) {
		b[k] = v[0]
	}
	out, _ := json.Marshal(b)
	return string(out)
}

func signedIn(t *testing.T, e *env, origin Origin) *http.Cookie {
	t.Helper()
	tok, _, err := e.s.Auth.CreateSession(bg, string(origin), "test")
	if err != nil {
		t.Fatal(err)
	}
	return &http.Cookie{Name: sessionCookie, Value: tok}
}

func decide(e *env, cookie *http.Cookie, body string, mutate ...func(*http.Request)) *httptest.ResponseRecorder {
	r := asRemote(OriginTunnel, "POST", "/oauth/authorize/decision", body)
	if cookie != nil {
		r.AddCookie(cookie)
	}
	for _, m := range mutate {
		if m != nil {
			m(r)
		}
	}
	return e.serve(r)
}

type decisionBodyOut struct {
	Redirect string `json:"redirect"`
}

func redirectOf(t *testing.T, rec *httptest.ResponseRecorder) *url.URL {
	t.Helper()
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("decision = %d %s %v", rec.Code, rec.Body, rec.Header())
	}
	u, err := url.Parse(decode[decisionBodyOut](t, rec.Body.Bytes()).Redirect)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func liveGrants(t *testing.T, e *env) []oauth.Grant {
	t.Helper()
	gs, err := e.s.Grants.ListGrants(bg)
	if err != nil {
		t.Fatal(err)
	}
	return gs
}

func TestDecisionNeedsASignedInSameOriginBrowser(t *testing.T) {
	e := oauthEnv(t, true)
	c := newClient(t, e, "Claude", claudeCB)
	body := decisionBody(c, claudeCB, true, []string{"read"})
	cookie := signedIn(t, e, OriginTunnel)
	cases := []struct {
		name   string
		cookie *http.Cookie
		mutate func(*http.Request)
		status int
	}{
		{"no cookie", nil, nil, 401},
		{"unknown session", &http.Cookie{Name: sessionCookie, Value: "nope"}, nil, 401},
		{"cross-site origin", cookie, func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }, 403},
		{"no origin header", cookie, func(r *http.Request) { r.Header.Del("Origin") }, 403},
		{"daemon token instead of a login", nil, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+daemonToken) }, 401},
	}
	for _, tc := range cases {
		rec := decide(e, tc.cookie, body, tc.mutate)
		if rec.Code != tc.status {
			t.Errorf("%s = %d %s, want %d", tc.name, rec.Code, rec.Body, tc.status)
		}
		if gs := liveGrants(t, e); len(gs) != 0 {
			t.Fatalf("%s recorded a grant: %+v", tc.name, gs)
		}
	}
	// a browser on this Mac signs in with the same cookie and gets no exemption
	local := localReq("POST", "/oauth/authorize/decision", strings.NewReader(body))
	local.Header.Set("Origin", "http://"+local.Host)
	if rec := e.serve(local); rec.Code != 401 {
		t.Errorf("local without a cookie = %d %s, want 401", rec.Code, rec.Body)
	}
	if rec := decide(e, cookie, body); rec.Code != 200 {
		t.Errorf("signed in, same origin = %d %s, want 200", rec.Code, rec.Body)
	}
}

func TestDecisionAllowRecordsTheGrantAndRedirectsWithAOneTimeCode(t *testing.T) {
	e := oauthEnv(t, true)
	c := newClient(t, e, "Claude", claudeCB+"?via=claude", "http://127.0.0.1/cb")
	cookie := signedIn(t, e, OriginTunnel)

	u := redirectOf(t, decide(e, cookie, decisionBody(c, claudeCB+"?via=claude", true, []string{"read", "write", "approve"}, "state", "a b&c=d/é")))
	if u.Scheme != "https" || u.Host != "claude.ai" || u.Path != "/api/mcp/auth_callback" {
		t.Fatalf("redirect = %s", u)
	}
	q := u.Query()
	if q.Get("state") != "a b&c=d/é" || q.Get("via") != "claude" || q.Get("error") != "" || q.Get("code") == "" {
		t.Fatalf("redirect query = %v", q)
	}
	gs := liveGrants(t, e)
	if len(gs) != 1 || gs[0].Kind != "oauth" || gs[0].ClientID != c.ID || gs[0].Name != "Claude" ||
		!reflect.DeepEqual(gs[0].Scopes, []string{"read", "write", "approve"}) {
		t.Fatalf("grants = %+v", gs)
	}
	code, err := e.s.Grants.ConsumeCode(bg, q.Get("code"))
	if err != nil || code.GrantID != gs[0].ID || code.ClientID != c.ID || code.RedirectURI != claudeCB+"?via=claude" ||
		code.CodeChallenge != s256(testVerifier) || code.Resource != mcpResource {
		t.Fatalf("code = %+v, %v", code, err)
	}

	// a loopback client comes back to the port it asked for, and an empty tick list still grants read
	u = redirectOf(t, decide(e, cookie, decisionBody(c, "http://127.0.0.1:53211/cb", true, nil)))
	if u.Host != "127.0.0.1:53211" || u.Path != "/cb" || u.Query().Get("code") == "" {
		t.Fatalf("loopback redirect = %s", u)
	}
	if gs = liveGrants(t, e); len(gs) != 2 || !reflect.DeepEqual(gs[1].Scopes, []string{"read"}) {
		t.Fatalf("grants = %+v", gs)
	}
}

func TestDecisionDenyRedirectsWithAccessDeniedAndTheState(t *testing.T) {
	e := oauthEnv(t, true)
	c := newClient(t, e, "Claude", "cursor://anysphere.cursor-mcp/oauth/callback")
	cookie := signedIn(t, e, OriginTunnel)
	u := redirectOf(t, decide(e, cookie, decisionBody(c, "cursor://anysphere.cursor-mcp/oauth/callback", false, []string{"read", "admin"}, "state", "xyz 1")))
	q := u.Query()
	if u.Scheme != "cursor" || u.Host != "anysphere.cursor-mcp" || u.Path != "/oauth/callback" ||
		q.Get("error") != "access_denied" || q.Get("state") != "xyz 1" || q.Get("code") != "" {
		t.Fatalf("redirect = %s", u)
	}
	if gs := liveGrants(t, e); len(gs) != 0 {
		t.Fatalf("a denial recorded a grant: %+v", gs)
	}
}

func TestDecisionRefusesWhatAuthorizeRefuses(t *testing.T) {
	e := oauthEnv(t, true)
	c := newClient(t, e, "Claude", claudeCB)
	cookie := signedIn(t, e, OriginTunnel)
	cases := []struct {
		name string
		body string
		code string
	}{
		{"another redirect", decisionBody(c, "https://evil.example/cb", true, []string{"read"}), "invalid_redirect"},
		{"another redirect on a denial", decisionBody(c, "https://evil.example/cb", false, nil), "invalid_redirect"},
		{"unknown client", decisionBody(c, claudeCB, true, []string{"read"}, "client_id", "cli_nope"), "invalid_client"},
		{"plain PKCE", decisionBody(c, claudeCB, true, []string{"read"}, "code_challenge_method", "plain"), "invalid_request"},
		{"unknown scope", decisionBody(c, claudeCB, true, []string{"read", "root"}), "invalid_scope"},
		{"not JSON", "allow=true", "invalid_request"},
	}
	for _, tc := range cases {
		rec := decide(e, cookie, tc.body)
		wantOAuthErr(t, rec, 400, tc.code)
		if loc := rec.Header().Get("Location"); loc != "" {
			t.Errorf("%s redirected to %q", tc.name, loc)
		}
		if gs := liveGrants(t, e); len(gs) != 0 {
			t.Fatalf("%s recorded a grant: %+v", tc.name, gs)
		}
		if t.Failed() {
			t.Fatalf("case %q", tc.name)
		}
	}
}

func TestAnAllowWhoseCodeIsNeverExchangedLeavesNoGrantBehind(t *testing.T) {
	e := tokenSetup(t)
	pat, _, err := e.s.Grants.CreatePAT(bg, "script", []string{"read"}, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	abandoned := e.code(t, claudeCB, "read") // the sign-in was allowed, but the client never came back with the code
	exchanged := wantTokens(t, e.exchange(e.code(t, claudeCB, "read", "write")))
	if !e.authenticates(exchanged.AccessToken) {
		t.Fatal("setup: the exchanged token doesn't work")
	}
	// a sign-in whose code is still good is not swept, however often the list is read
	pending := e.code(t, claudeCB, "read")
	if _, err := e.s.Grants.ListGrants(bg); err != nil {
		t.Fatal(err)
	}
	wantTokens(t, e.exchange(pending))
	*e.now = e.now.Add(oauth.CodeTTL + time.Second)
	gs, err := e.s.Grants.ListGrants(bg)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, g := range gs {
		kinds = append(kinds, g.Kind+":"+g.Name)
	}
	if len(gs) != 3 {
		t.Errorf("grants after the code TTL = %v, want the PAT and the two exchanged sign-ins only", kinds)
	}
	if gs, _ := e.s.Grants.ListGrants(bg); !slices.ContainsFunc(gs, func(g oauth.Grant) bool { return g.ID == pat.ID }) {
		t.Errorf("the PAT was swept: %v", kinds)
	}
	// and the abandoned code opens nothing
	if rec := e.exchange(abandoned); rec.Code != http.StatusBadRequest {
		t.Errorf("exchanging the abandoned code = %d, want 400", rec.Code)
	}
}

func TestAnAssistantConnectingTellsTheBoard(t *testing.T) {
	e := oauthEnv(t, true)
	c := newClient(t, e, "Claude", claudeCB)
	cookie := signedIn(t, e, OriginTunnel)
	before, _ := e.events.Latest(bg)
	redirectOf(t, decide(e, cookie, decisionBody(c, claudeCB, true, []string{"read"}, "state", "s")))
	if n := grantEvents(t, e, before); n != 1 {
		t.Fatalf("grants.changed after an allow = %d, want 1", n)
	}
	before, _ = e.events.Latest(bg)
	redirectOf(t, decide(e, cookie, decisionBody(c, claudeCB, false, nil, "state", "s")))
	if n := grantEvents(t, e, before); n != 0 {
		t.Fatalf("a denied sign-in published grants.changed %d times", n)
	}
}
