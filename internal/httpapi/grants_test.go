package httpapi

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/events"
	"github.com/AlexanderTar/swarmrun/internal/oauth"
)

type grantJSON struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Kind             string   `json:"kind"`
	ClientName       string   `json:"client_name"`
	Scopes           []string `json:"scopes"`
	CreatedAt        int64    `json:"created_at"`
	LastUsedAt       *int64   `json:"last_used_at"`
	ExpiresAt        *int64   `json:"expires_at"`
	LastRedirectHost string   `json:"last_redirect_host"`
}

// createPAT makes a personal access token over the local API and returns it with its grant.
func createPAT(t *testing.T, e *env, body map[string]any) (grantJSON, string) {
	t.Helper()
	code, out := e.api("POST", "/api/auth/grants", body)
	if code != 201 {
		t.Fatalf("create grant = %d %s", code, out)
	}
	res := decode[struct {
		Grant grantJSON `json:"grant"`
		Token string    `json:"token"`
	}](t, out)
	return res.Grant, res.Token
}

func listGrants(t *testing.T, e *env) []grantJSON {
	t.Helper()
	code, out := e.api("GET", "/api/auth/grants", nil)
	if code != 200 {
		t.Fatalf("list grants = %d %s", code, out)
	}
	return decode[struct {
		Grants []grantJSON `json:"grants"`
	}](t, out).Grants
}

func TestCreatePATIsLocalOnlyAndPrintsTheTokenOnce(t *testing.T) {
	e, _ := authEnv(t)
	g, tok := createPAT(t, e, map[string]any{"name": "ci", "scopes": []string{"write"}})
	if !strings.HasPrefix(tok, "swpat_") || g.Kind != "pat" || g.Name != "ci" || !reflect.DeepEqual(g.Scopes, []string{"read", "write"}) {
		t.Fatalf("grant %+v token prefix ok=%v", g, strings.HasPrefix(tok, "swpat_"))
	}
	if g.ExpiresAt == nil || time.UnixMilli(*g.ExpiresAt).Sub(time.Now().Add(90*24*time.Hour)).Abs() > time.Minute {
		t.Fatalf("default expiry = %v, want about 90 days", g.ExpiresAt)
	}
	code, out := e.api("GET", "/api/auth/grants", nil)
	if code != 200 || strings.Contains(string(out), tok) {
		t.Fatalf("the list must never carry the token: %d", code)
	}
	if p, ok := e.s.Grants.Authenticate(bg, tok); !ok || p.GrantID != g.ID {
		t.Fatal("the printed token does not authenticate")
	}

	code, out = e.call("POST", "/api/auth/grants", map[string]any{"name": "x"}, "")
	wantErr(t, code, out, 401, "unauthorized", "Missing or invalid token.")
	for _, origin := range []Origin{OriginLAN, OriginTunnel} {
		cookie := login(t, e, origin)
		rec := serve(e, withCookie(asRemote(origin, "POST", "/api/auth/grants", `{"name":"remote"}`), cookie))
		wantErr(t, rec.Code, rec.Body.Bytes(), 404, "not_found", "Unknown API route.")
	}
	if n := len(listGrants(t, e)); n != 1 {
		t.Fatalf("a refused create still made a grant: %d grants", n)
	}
}

func TestCreatePATValidatesInput(t *testing.T) {
	e, _ := authEnv(t)
	for name, body := range map[string]map[string]any{
		"no name":      {"scopes": []string{"write"}},
		"bad scope":    {"name": "x", "scopes": []string{"root"}},
		"over a year":  {"name": "x", "ttl_seconds": int64(oauth.MaxPATTTL/time.Second) + 1},
		"negative ttl": {"name": "x", "ttl_seconds": -5},
	} {
		code, out := e.api("POST", "/api/auth/grants", body)
		if code != 400 {
			t.Errorf("%s: status %d %s, want 400", name, code, out)
		}
	}
	g, _ := createPAT(t, e, map[string]any{"name": "short", "ttl_seconds": 3600})
	if time.UnixMilli(*g.ExpiresAt).Sub(time.Now().Add(time.Hour)).Abs() > time.Minute {
		t.Fatalf("ttl_seconds ignored: expires %v", time.UnixMilli(*g.ExpiresAt))
	}
	if n := len(listGrants(t, e)); n != 1 {
		t.Fatalf("invalid creates left grants behind: %d", n)
	}
}

func TestGrantsListAndRevokeWorkLocallyWithTheDaemonTokenAndRemotelyWithTheCookie(t *testing.T) {
	e, _ := authEnv(t)
	g, tok := createPAT(t, e, map[string]any{"name": "ci"})
	for _, origin := range []Origin{OriginLAN, OriginTunnel} {
		cookie := login(t, e, origin)
		rec := serve(e, withCookie(asRemote(origin, "GET", "/api/auth/grants", ""), cookie))
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), g.ID) {
			t.Fatalf("%s: list with a cookie = %d %s", origin, rec.Code, rec.Body)
		}
		rec = serve(e, asRemote(origin, "GET", "/api/auth/grants", ""))
		wantErr(t, rec.Code, rec.Body.Bytes(), 401, "unauthorized", "Missing or invalid token.")
		// the daemon token never works from outside this Mac
		rec = serve(e, remoteReq(origin, "GET", "/api/auth/grants", daemonToken))
		wantErr(t, rec.Code, rec.Body.Bytes(), 401, "unauthorized", "Missing or invalid token.")
	}

	// revoke from a phone with the cookie
	cookie := login(t, e, OriginTunnel)
	rec := serve(e, withCookie(asRemote(OriginTunnel, "DELETE", "/api/auth/grants/"+g.ID, ""), cookie))
	if rec.Code != 204 {
		t.Fatalf("remote revoke = %d %s", rec.Code, rec.Body)
	}
	if _, ok := e.s.Grants.Authenticate(bg, tok); ok {
		t.Fatal("the token still works after its grant was revoked")
	}
	if n := len(listGrants(t, e)); n != 0 {
		t.Fatalf("revoked grant still listed: %d", n)
	}
	code, out := e.api("DELETE", "/api/auth/grants/"+g.ID, nil)
	wantErr(t, code, out, 404, "not_found", "No such grant.")

	// and locally with the daemon token
	g2, tok2 := createPAT(t, e, map[string]any{"name": "again"})
	if code, out := e.api("DELETE", "/api/auth/grants/"+g2.ID, nil); code != 204 {
		t.Fatalf("local revoke = %d %s", code, out)
	}
	if _, ok := e.s.Grants.Authenticate(bg, tok2); ok {
		t.Fatal("the token still works after a local revoke")
	}
}

func TestPatchGrantChangesScopesForAnAlreadyIssuedToken(t *testing.T) {
	e, _ := authEnv(t)
	g, tok := createPAT(t, e, map[string]any{"name": "ci", "scopes": []string{"write", "control", "approve"}})

	code, out := e.api("PATCH", "/api/auth/grants/"+g.ID, map[string]any{"scopes": []string{"write"}})
	if code != 200 {
		t.Fatalf("local patch = %d %s", code, out)
	}
	if got := decode[grantJSON](t, out).Scopes; !reflect.DeepEqual(got, []string{"read", "write"}) {
		t.Fatalf("patch returned scopes %v", got)
	}
	if p, ok := e.s.Grants.Authenticate(bg, tok); !ok || !reflect.DeepEqual(p.Scopes, []string{"read", "write"}) {
		t.Fatalf("the issued token now has %+v, %v", p, ok)
	}

	cookie := login(t, e, OriginTunnel) // a cookie may widen as well as narrow
	rec := serve(e, withCookie(asRemote(OriginTunnel, "PATCH", "/api/auth/grants/"+g.ID, `{"scopes":["control","admin"]}`), cookie))
	if rec.Code != 200 {
		t.Fatalf("remote patch = %d %s", rec.Code, rec.Body)
	}
	if p, _ := e.s.Grants.Authenticate(bg, tok); !reflect.DeepEqual(p.Scopes, []string{"read", "control", "admin"}) {
		t.Fatalf("after the remote patch the token has %v", p.Scopes)
	}

	rec = serve(e, asRemote(OriginTunnel, "PATCH", "/api/auth/grants/"+g.ID, `{"scopes":["admin"]}`))
	wantErr(t, rec.Code, rec.Body.Bytes(), 401, "unauthorized", "Missing or invalid token.")
	code, out = e.api("PATCH", "/api/auth/grants/"+g.ID, map[string]any{"scopes": []string{"root"}})
	if code != 400 {
		t.Fatalf("bad scope = %d %s, want 400", code, out)
	}
	code, out = e.api("PATCH", "/api/auth/grants/nope", map[string]any{"scopes": []string{"write"}})
	wantErr(t, code, out, 404, "not_found", "No such grant.")
}

func TestListShowsLastUseAndRedirectHost(t *testing.T) {
	e, _ := authEnv(t)
	g, tok := createPAT(t, e, map[string]any{"name": "ci"})
	if got := listGrants(t, e)[0]; got.LastUsedAt != nil || got.LastRedirectHost != "" {
		t.Fatalf("a fresh grant shows use: %+v", got)
	}
	e.s.Grants.Authenticate(bg, tok)
	if err := e.s.Grants.SetRedirectHost(bg, g.ID, "muse.example.com"); err != nil {
		t.Fatal(err)
	}
	got := listGrants(t, e)[0]
	if got.LastUsedAt == nil || time.Until(time.UnixMilli(*got.LastUsedAt)).Abs() > time.Minute || got.LastRedirectHost != "muse.example.com" {
		t.Fatalf("list = %+v", got)
	}
}

func TestAssistantTokensNeverReachTheAuthRoutes(t *testing.T) {
	e, _ := authEnv(t)
	g, pat := createPAT(t, e, map[string]any{"name": "ci", "scopes": []string{"write", "control", "approve", "admin"}})
	// an OAuth grant's access token, as the sign-in flow would issue it
	if _, err := e.s.DB.Exec(`INSERT INTO assistant_clients(id, name, redirect_uris_json, created_at) VALUES ('cli_1', 'Muse', '[]', 0)`); err != nil {
		t.Fatal(err)
	}
	og, err := e.s.Grants.CreateGrant(bg, "cli_1", "Muse", []string{"write", "control", "approve", "admin"})
	if err != nil {
		t.Fatal(err)
	}
	access, _, _ := e.s.Grants.IssueToken(bg, og.ID, oauth.KindAccess, time.Hour)

	routes := []struct{ method, path, body string }{
		{"GET", "/api/auth/grants", ""},
		{"POST", "/api/auth/grants", `{"name":"escalate"}`},
		{"DELETE", "/api/auth/grants/" + g.ID, ""},
		{"PATCH", "/api/auth/grants/" + g.ID, `{"scopes":["admin"]}`},
		{"GET", "/api/auth/credentials", ""},
		{"DELETE", "/api/auth/sessions", ""},
	}
	for _, tok := range []string{pat, access} {
		for _, rt := range routes {
			var rd *strings.Reader
			if rt.body != "" {
				rd = strings.NewReader(rt.body)
			} else {
				rd = strings.NewReader("")
			}
			r := httptest.NewRequest(rt.method, rt.path, rd)
			r.RemoteAddr, r.Host = "127.0.0.1:5000", "127.0.0.1:7777"
			r.Header.Set("Authorization", "Bearer "+tok)
			rec := serve(e, r)
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("%s %s with an assistant token = %d %s, want 401", rt.method, rt.path, rec.Code, rec.Body)
			}
		}
	}
	if len(listGrants(t, e)) != 2 {
		t.Fatal("an assistant token changed the grants")
	}
}

// twoGrants makes a personal access token and an OAuth grant's access token, both live.
func twoGrants(t *testing.T, e *env) (pat, access string) {
	t.Helper()
	_, pat = createPAT(t, e, map[string]any{"name": "ci"})
	if _, err := e.s.DB.Exec(`INSERT INTO assistant_clients(id, name, redirect_uris_json, created_at) VALUES ('cli_1', 'Muse', '[]', 0)`); err != nil {
		t.Fatal(err)
	}
	og, err := e.s.Grants.CreateGrant(bg, "cli_1", "Muse", nil)
	if err != nil {
		t.Fatal(err)
	}
	access, _, err = e.s.Grants.IssueToken(bg, og.ID, oauth.KindAccess, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	for _, tok := range []string{pat, access} {
		if _, ok := e.s.Grants.Authenticate(bg, tok); !ok {
			t.Fatal("a fresh token does not authenticate")
		}
	}
	return pat, access
}

func TestChangingThePasswordRevokesEveryGrant(t *testing.T) {
	e, _ := authEnv(t)
	pat, access := twoGrants(t, e)
	code, out := e.api("PUT", "/api/auth/credentials", map[string]string{"email": testEmail, "password": "another long password"})
	if code != 204 {
		t.Fatalf("set credentials = %d %s", code, out)
	}
	for _, tok := range []string{pat, access} {
		if _, ok := e.s.Grants.Authenticate(bg, tok); ok {
			t.Fatal("a token survived a password change")
		}
	}
	if n := len(listGrants(t, e)); n != 0 {
		t.Fatalf("%d grants listed after a password change", n)
	}
}

func TestAWeakPasswordRevokesNothing(t *testing.T) {
	e, _ := authEnv(t)
	pat, _ := twoGrants(t, e)
	if code, _ := e.api("PUT", "/api/auth/credentials", map[string]string{"email": testEmail, "password": "short"}); code != 400 {
		t.Fatalf("weak password = %d, want 400", code)
	}
	if _, ok := e.s.Grants.Authenticate(bg, pat); !ok {
		t.Fatal("a refused password change revoked a grant")
	}
}

func TestLogoutAllRevokesEveryGrantButASingleLogoutDoesNot(t *testing.T) {
	e, _ := authEnv(t)
	pat, access := twoGrants(t, e)

	cookie := login(t, e, OriginTunnel)
	rec := serve(e, withCookie(asRemote(OriginTunnel, "POST", "/api/auth/logout", ""), cookie))
	if rec.Code != 204 {
		t.Fatalf("logout = %d", rec.Code)
	}
	if _, ok := e.s.Grants.Authenticate(bg, pat); !ok {
		t.Fatal("signing one browser out revoked an assistant")
	}

	if code, out := e.api("DELETE", "/api/auth/sessions", nil); code != 204 {
		t.Fatalf("logout-all = %d %s", code, out)
	}
	for _, tok := range []string{pat, access} {
		if _, ok := e.s.Grants.Authenticate(bg, tok); ok {
			t.Fatal("a token survived logout-all")
		}
	}
}

// grantEvents counts the grants.changed events published after seq.
func grantEvents(t *testing.T, e *env, after int64) int {
	t.Helper()
	evs, err := e.events.After(bg, after, 50)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, ev := range evs {
		if ev.Type == events.GrantsChanged {
			n++
		}
	}
	return n
}

func TestCreatingChangingAndRevokingAGrantTellsTheBoard(t *testing.T) {
	e, _ := authEnv(t)
	mark := func() int64 { v, _ := e.events.Latest(bg); return v }

	before := mark()
	g, _ := createPAT(t, e, map[string]any{"name": "ci"})
	if n := grantEvents(t, e, before); n != 1 {
		t.Fatalf("grants.changed after create = %d, want 1", n)
	}
	before = mark()
	if code, out := e.api("PATCH", "/api/auth/grants/"+g.ID, map[string]any{"scopes": []string{"write"}}); code != 200 {
		t.Fatalf("patch = %d %s", code, out)
	}
	if n := grantEvents(t, e, before); n != 1 {
		t.Fatalf("grants.changed after patch = %d, want 1", n)
	}
	before = mark()
	if code, out := e.api("DELETE", "/api/auth/grants/"+g.ID, nil); code != 204 {
		t.Fatalf("revoke = %d %s", code, out)
	}
	if n := grantEvents(t, e, before); n != 1 {
		t.Fatalf("grants.changed after revoke = %d, want 1", n)
	}
	before = mark()
	if code, _ := e.api("DELETE", "/api/auth/grants/"+g.ID, nil); code != 404 {
		t.Fatalf("second revoke = %d, want 404", code)
	}
	if n := grantEvents(t, e, before); n != 0 {
		t.Fatalf("a revoke that changed nothing published grants.changed %d times", n)
	}
}

func TestRevokingEveryGrantAtOnceTellsTheBoard(t *testing.T) {
	for _, c := range []struct {
		name, method, path string
		body               any
	}{
		{"logout-all", "DELETE", "/api/auth/sessions", nil},
		{"password change", "PUT", "/api/auth/credentials", map[string]string{"email": testEmail, "password": "a brand new password"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, _ := authEnv(t)
			twoGrants(t, e)
			before, _ := e.events.Latest(bg)
			if code, out := e.api(c.method, c.path, c.body); code != 204 {
				t.Fatalf("%s = %d %s", c.name, code, out)
			}
			if n := grantEvents(t, e, before); n != 1 {
				t.Fatalf("grants.changed after %s = %d, want 1", c.name, n)
			}
		})
	}
}
