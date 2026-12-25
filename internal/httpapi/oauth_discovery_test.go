package httpapi

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

const tunnelPublic = "https://r.example"

// oauthEnv is a server with a tunnel at wss://r.example and a login (or none).
func oauthEnv(t *testing.T, creds bool, opts ...func(*Deps)) *env {
	t.Helper()
	withOwnIPs(t, "192.168.1.20")
	ft := &fakeTunnel{st: TunnelStatus{Enabled: true, State: "connected", URL: "wss://r.example", PublicURL: tunnelPublic}}
	web := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "board") })
	return newEnv(t, append([]func(*Deps){func(d *Deps) {
		d.Tunnel, d.Web = ft, web
		d.HasCredentials = func(context.Context) bool { return creds }
	}}, opts...)...)
}

func (e *env) serve(r *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	e.s.Handler().ServeHTTP(rec, r)
	return rec
}

type oauthErrBody struct {
	Error       string `json:"error"`
	Description string `json:"error_description"`
}

func wantOAuthErr(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q, want JSON (body %q)", ct, rec.Body)
	}
	got := decode[oauthErrBody](t, rec.Body.Bytes())
	if rec.Code != status || got.Error != code || got.Description == "" {
		t.Errorf("= %d %+v, want %d %q with a description", rec.Code, got, status, code)
	}
}

func TestDiscoveryDocumentsPointAtTheTunnel(t *testing.T) {
	e := oauthEnv(t, true)
	wantPRM := map[string]any{
		"resource":                 tunnelPublic + "/assistant/mcp",
		"authorization_servers":    []any{tunnelPublic},
		"bearer_methods_supported": []any{"header"},
		"scopes_supported":         []any{"read", "write", "control", "approve", "admin"},
	}
	for _, origin := range []Origin{OriginTunnel, OriginLocal} {
		mk := func(path string) *http.Request {
			if origin == OriginLocal {
				return localReq("GET", path, nil)
			}
			return remoteReq(origin, "GET", path, "")
		}
		for _, path := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/assistant/mcp"} {
			rec := e.serve(mk(path))
			if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
				t.Fatalf("%s %s = %d %s", origin, path, rec.Code, rec.Body)
			}
			if got := decode[map[string]any](t, rec.Body.Bytes()); !reflect.DeepEqual(got, wantPRM) {
				t.Errorf("%s %s = %v, want %v", origin, path, got, wantPRM)
			}
		}
		rec := e.serve(mk("/.well-known/oauth-authorization-server"))
		if rec.Code != 200 {
			t.Fatalf("%s AS metadata = %d %s", origin, rec.Code, rec.Body)
		}
		want := map[string]any{
			"issuer":                                tunnelPublic,
			"authorization_endpoint":                tunnelPublic + "/oauth/authorize",
			"token_endpoint":                        tunnelPublic + "/oauth/token",
			"registration_endpoint":                 tunnelPublic + "/oauth/register",
			"response_types_supported":              []any{"code"},
			"grant_types_supported":                 []any{"authorization_code", "refresh_token"},
			"code_challenge_methods_supported":      []any{"S256"},
			"token_endpoint_auth_methods_supported": []any{"none"},
			"scopes_supported":                      []any{"read", "write", "control", "approve", "admin"},
		}
		if got := decode[map[string]any](t, rec.Body.Bytes()); !reflect.DeepEqual(got, want) {
			t.Errorf("%s AS metadata = %v, want %v", origin, got, want)
		}
	}
}

func TestDiscoveryIgnoresRequestHeaders(t *testing.T) {
	e := oauthEnv(t, true)
	r := remoteReq(OriginTunnel, "GET", "/.well-known/oauth-authorization-server", "")
	r.Host = "evil.example"
	r.Header.Set("X-Forwarded-Host", "evil.example")
	r.Header.Set("X-Forwarded-Proto", "http")
	r.Header.Set("Forwarded", "host=evil.example;proto=http")
	rec := e.serve(r)
	if got := decode[map[string]any](t, rec.Body.Bytes())["issuer"]; rec.Code != 200 || got != tunnelPublic {
		t.Fatalf("issuer = %v (status %d), want %s whatever the headers say", got, rec.Code, tunnelPublic)
	}
}

func TestUnauthorizedPointerNamesTheResourceMetadata(t *testing.T) {
	e := oauthEnv(t, true)
	rec := httptest.NewRecorder()
	e.s.unauthorizedBearer(rec, remoteReq(OriginTunnel, "POST", "/assistant/mcp", ""))
	want := `Bearer resource_metadata="` + tunnelPublic + `/.well-known/oauth-protected-resource/assistant/mcp"`
	if rec.Code != 401 || rec.Header().Get("WWW-Authenticate") != want {
		t.Fatalf("= %d, WWW-Authenticate %q, want 401 and %q", rec.Code, rec.Header().Get("WWW-Authenticate"), want)
	}
	if got := decode[oauthErrBody](t, rec.Body.Bytes()); got.Error != "invalid_token" {
		t.Errorf("body error = %q, want invalid_token", got.Error)
	}
}

func TestUnknownWellKnownIsJSON404NotTheBoard(t *testing.T) {
	e := oauthEnv(t, true)
	for _, path := range []string{"/.well-known/openid-configuration", "/.well-known/oauth-authorization-server/assistant/mcp", "/.well-known/nope", "/oauth/nope"} {
		for _, r := range []*http.Request{localReq("GET", path, nil), remoteReq(OriginTunnel, "GET", path, "")} {
			rec := e.serve(r)
			if strings.Contains(rec.Body.String(), "board") {
				t.Errorf("%s served the board page", path)
			}
			wantOAuthErr(t, rec, 404, "not_found")
		}
	}
}

func TestOAuthPathsAreInvisibleOnLAN(t *testing.T) {
	for _, creds := range []bool{true, false} {
		e := oauthEnv(t, creds)
		for _, rt := range []struct{ method, path string }{
			{"GET", "/.well-known/oauth-protected-resource"},
			{"GET", "/.well-known/oauth-protected-resource/assistant/mcp"},
			{"GET", "/.well-known/oauth-authorization-server"},
			{"GET", "/.well-known/nope"},
			{"POST", "/oauth/register"},
			{"GET", "/oauth/nope"},
		} {
			rec := e.serve(remoteReq(OriginLAN, rt.method, rt.path, ""))
			wantOAuthErr(t, rec, 404, "not_found")
		}
	}
}

func TestOAuthPathsAnswerSetupRequiredAsJSON(t *testing.T) {
	e := oauthEnv(t, false)
	for _, rt := range []struct{ method, path string }{
		{"GET", "/.well-known/oauth-protected-resource"},
		{"GET", "/.well-known/oauth-protected-resource/assistant/mcp"},
		{"GET", "/.well-known/oauth-authorization-server"},
		{"GET", "/.well-known/nope"},
		{"POST", "/oauth/register"},
		{"GET", "/oauth/nope"},
	} {
		rec := e.serve(remoteReq(OriginTunnel, rt.method, rt.path, ""))
		if strings.Contains(rec.Body.String(), "<") {
			t.Errorf("%s %s answered HTML: %q", rt.method, rt.path, rec.Body)
		}
		wantOAuthErr(t, rec, 503, "setup_required")
	}
	// this Mac needs no login, so it still gets the document
	if rec := e.serve(localReq("GET", "/.well-known/oauth-authorization-server", nil)); rec.Code != 200 {
		t.Fatalf("local AS metadata before auth set = %d %s", rec.Code, rec.Body)
	}
}

func TestDiscoveryWithoutATunnelIsNotFound(t *testing.T) {
	e := oauthEnv(t, true, func(d *Deps) { d.Tunnel = nil })
	rec := e.serve(localReq("GET", "/.well-known/oauth-authorization-server", nil))
	wantOAuthErr(t, rec, 404, "not_found")
}
