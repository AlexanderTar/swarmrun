package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/oauth"
)

// register posts a registration as a tunnel caller coming from ip.
func register(e *env, ip string, body any) *httptest.ResponseRecorder {
	b, _ := json.Marshal(body)
	r := asRemote(OriginTunnel, "POST", "/oauth/register", string(b))
	r.Header.Set("X-Forwarded-For", ip)
	return e.serve(r)
}

type registration struct {
	ClientID                string   `json:"client_id"`
	ClientSecret            string   `json:"client_secret"`
	ClientName              string   `json:"client_name"`
	RedirectURIs            []string `json:"redirect_uris"`
	GrantTypes              []string `json:"grant_types"`
	ResponseTypes           []string `json:"response_types"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
	IssuedAt                int64    `json:"client_id_issued_at"`
}

func TestRegisterAcceptsGrokBotsRedirectSet(t *testing.T) {
	e := oauthEnv(t, true)
	uris := []string{"https://grok.com/connectors-oauth-exchange-code/", "https://www.cursor.com/agents/mcp/oauth/callback", "cursor://anysphere.cursor-mcp/oauth/callback"}
	rec := register(e, "203.0.113.5", map[string]any{"client_name": "Grok Bot", "redirect_uris": uris,
		"token_endpoint_auth_method": "none", "grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"}})
	if rec.Code != 201 || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("= %d %s", rec.Code, rec.Body)
	}
	got := decode[registration](t, rec.Body.Bytes())
	if got.ClientID == "" || got.ClientSecret != "" || got.ClientName != "Grok Bot" || !reflect.DeepEqual(got.RedirectURIs, uris) ||
		got.TokenEndpointAuthMethod != "none" || !reflect.DeepEqual(got.GrantTypes, []string{"authorization_code", "refresh_token"}) ||
		!reflect.DeepEqual(got.ResponseTypes, []string{"code"}) || got.IssuedAt == 0 {
		t.Fatalf("response = %+v", got)
	}
	stored, err := e.s.Grants.Client(bg, got.ClientID)
	if err != nil || !reflect.DeepEqual(stored.RedirectURIs, uris) {
		t.Fatalf("stored client = %+v, %v", stored, err)
	}
}

func TestRegisterRefusesWhatIsNotAPublicClientWithRedirects(t *testing.T) {
	e := oauthEnv(t, true)
	cases := []struct {
		name string
		body string
		code string
	}{
		{"no redirect_uris", `{"client_name":"x"}`, "invalid_redirect_uri"},
		{"javascript redirect", `{"redirect_uris":["javascript:alert(1)"]}`, "invalid_redirect_uri"},
		{"confidential client", `{"redirect_uris":["https://a.example/cb"],"token_endpoint_auth_method":"client_secret_basic"}`, "invalid_client_metadata"},
		{"implicit flow", `{"redirect_uris":["https://a.example/cb"],"grant_types":["implicit"]}`, "invalid_client_metadata"},
		{"not JSON", `redirect_uris=x`, "invalid_client_metadata"},
		{"huge body", `{"client_name":"` + strings.Repeat("a", 40<<10) + `"}`, "invalid_client_metadata"},
	}
	for i, c := range cases {
		r := asRemote(OriginTunnel, "POST", "/oauth/register", c.body)
		r.Header.Set("X-Forwarded-For", "203.0.113."+strconv.Itoa(i)) // a fresh IP each, so the rate limit stays out of it
		rec := e.serve(r)
		wantOAuthErr(t, rec, 400, c.code)
		if t.Failed() {
			t.Fatalf("case %q", c.name)
		}
	}
}

func TestRegisterStopsAtFiftyClients(t *testing.T) {
	e := oauthEnv(t, true)
	for i := range oauth.MaxClients {
		if _, err := e.s.Grants.RegisterClient(bg, "c"+strconv.Itoa(i), []string{"https://a.example/cb"}); err != nil {
			t.Fatal(err)
		}
	}
	rec := register(e, "203.0.113.9", map[string]any{"redirect_uris": []string{"https://a.example/cb"}})
	wantOAuthErr(t, rec, 503, "temporarily_unavailable")
}

func TestRegisterCountsOnlyRefusalsAgainstTheCallerIP(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	e := oauthEnv(t, true, func(d *Deps) { d.Now = func() time.Time { return now } })
	good := map[string]any{"redirect_uris": []string{"https://a.example/cb"}}
	bad := map[string]any{"redirect_uris": []string{"javascript:alert(1)"}}
	for i := range 5 {
		wantOAuthErr(t, register(e, "203.0.113.7", bad), 400, "invalid_redirect_uri")
		if t.Failed() {
			t.Fatalf("refusal %d", i+1)
		}
	}
	rec := register(e, "203.0.113.7", good)
	wantOAuthErr(t, rec, 429, "rate_limited")
	if secs, err := strconv.Atoi(rec.Header().Get("Retry-After")); err != nil || secs <= 0 {
		t.Errorf("Retry-After = %q", rec.Header().Get("Retry-After"))
	}
	if rec := register(e, "203.0.113.8", good); rec.Code != 201 {
		t.Errorf("another IP = %d, want 201", rec.Code)
	}
	now = now.Add(16 * time.Minute)
	if rec := register(e, "203.0.113.7", good); rec.Code != 201 {
		t.Errorf("after the window = %d, want 201", rec.Code)
	}
}

func TestRegisterNeverLocksOutEveryone(t *testing.T) {
	e := oauthEnv(t, true)
	good := map[string]any{"redirect_uris": []string{"https://a.example/cb"}}
	bad := map[string]any{"redirect_uris": []string{"javascript:alert(1)"}}
	for i := range 40 { // one refusal each from 40 IPs
		register(e, "198.51.100."+strconv.Itoa(i), bad)
	}
	for i := range 10 { // registrations that work are never throttled, from one IP or many
		if rec := register(e, "203.0.113.7", good); rec.Code != 201 {
			t.Fatalf("success %d from one IP = %d %s", i+1, rec.Code, rec.Body)
		}
	}
	for i := range 20 {
		if rec := register(e, "192.0.2."+strconv.Itoa(i), good); rec.Code != 201 {
			t.Fatalf("success from IP %d = %d %s", i, rec.Code, rec.Body)
		}
	}
}

func TestRegisterLeavesTheLoginLimiterAlone(t *testing.T) {
	e := oauthEnv(t, true)
	body := map[string]any{"redirect_uris": []string{"javascript:alert(1)"}}
	for range 6 {
		register(e, "203.0.113.7", body)
	}
	if ok, _ := e.s.limiter.Allow("203.0.113.7"); !ok {
		t.Fatal("registering locked the password login for that IP")
	}
}

func TestRegisterOnlyAnswersPOST(t *testing.T) {
	e := oauthEnv(t, true)
	rec := e.serve(remoteReq(OriginTunnel, http.MethodGet, "/oauth/register", ""))
	wantOAuthErr(t, rec, 404, "not_found")
}
