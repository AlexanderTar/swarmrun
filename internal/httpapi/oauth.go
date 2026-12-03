package httpapi

import (
	"net/http"
	"strings"

	"github.com/AlexanderTar/swarmrun/internal/oauth"
)

// mcpPath is the assistant MCP endpoint, the OAuth protected resource.
const mcpPath = "/assistant/mcp"

// oauthRoutes are the public OAuth endpoints: discovery documents and, later,
// registration and sign-in. They answer tunnel and local callers only.
func (s *Server) oauthRoutes() []route {
	return []route{
		{"GET", "/.well-known/oauth-protected-resource", authOAuth, s.protectedResource},
		{"GET", "/.well-known/oauth-protected-resource" + mcpPath, authOAuth, s.protectedResource},
		{"GET", "/.well-known/oauth-authorization-server", authOAuth, s.authServerMetadata},
	}
}

// oauthErr writes an RFC 6749 style JSON error. These paths are read by OAuth
// clients, so they never get the board's HTML or the /api envelope.
func oauthErr(w http.ResponseWriter, status int, code, description string) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, status, map[string]string{"error": code, "error_description": description})
}

// oauthGate refuses what the OAuth paths must not answer and reports whether it did:
// lan callers see 404 (lan carries no TLS), and tunnel callers see JSON
// setup_required until a login exists.
func (s *Server) oauthGate(w http.ResponseWriter, r *http.Request, origin Origin) bool {
	switch {
	case origin == OriginLAN:
		oauthErr(w, http.StatusNotFound, "not_found", "Unknown route.")
		return true
	case origin != OriginLocal && (s.HasCredentials == nil || !s.HasCredentials(r.Context())):
		oauthErr(w, http.StatusServiceUnavailable, "setup_required", setupMessage)
		return true
	}
	return false
}

// oauthNotFound answers every other /oauth/* and /.well-known/* path.
func (s *Server) oauthNotFound(w http.ResponseWriter, _ *http.Request) {
	oauthErr(w, http.StatusNotFound, "not_found", "Unknown route.")
}

// issuer is the public https URL of this daemon, from the stored tunnel URL
// (wss becomes https) and never from request headers, which a caller controls.
func (s *Server) issuer(r *http.Request) (string, bool) {
	if s.Tunnel == nil {
		return "", false
	}
	u := strings.TrimRight(s.Tunnel.Status(r.Context()).PublicURL, "/")
	return u, u != ""
}

func (s *Server) protectedResource(w http.ResponseWriter, r *http.Request) {
	base, ok := s.issuer(r)
	if !ok {
		oauthErr(w, http.StatusNotFound, "not_found", "Remote access isn't set up.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"resource":                 base + mcpPath,
		"authorization_servers":    []string{base},
		"bearer_methods_supported": []string{"header"},
		"scopes_supported":         oauth.Scopes(),
	})
}

func (s *Server) authServerMetadata(w http.ResponseWriter, r *http.Request) {
	base, ok := s.issuer(r)
	if !ok {
		oauthErr(w, http.StatusNotFound, "not_found", "Remote access isn't set up.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                base,
		"authorization_endpoint":                base + "/oauth/authorize",
		"token_endpoint":                        base + "/oauth/token",
		"registration_endpoint":                 base + "/oauth/register",
		"response_types_supported":              []string{"code"},
		"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"none"},
		"scopes_supported":                      oauth.Scopes(),
	})
}

// unauthorizedBearer answers 401 with the pointer an MCP client follows to
// find the authorization server (RFC 9728): /assistant/mcp calls it for a
// missing or bad token.
func (s *Server) unauthorizedBearer(w http.ResponseWriter, r *http.Request) {
	challenge := "Bearer"
	if base, ok := s.issuer(r); ok {
		challenge += ` resource_metadata="` + base + `/.well-known/oauth-protected-resource` + mcpPath + `"`
	}
	w.Header().Set("WWW-Authenticate", challenge)
	oauthErr(w, http.StatusUnauthorized, "invalid_token", "Missing or invalid access token.")
}
