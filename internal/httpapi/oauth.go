package httpapi

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"slices"
	"strconv"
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
		{"POST", "/oauth/register", authOAuth, s.registerClient},
		{"GET", "/oauth/authorize", authOAuth, s.authorizePage},
		{"GET", "/oauth/authorize/info", authOAuth, s.authorizeInfo},
		{"POST", "/oauth/authorize/decision", authOAuth, s.authorizeDecision},
		{"POST", "/oauth/token", authOAuth, s.token},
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

const maxRegisterBody = 32 << 10

// registerClient is dynamic client registration (RFC 7591) for public clients.
// Only refused calls count against the caller's IP, so a flood of bad requests
// is slowed per source while real registrations are limited by the client cap.
func (s *Server) registerClient(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r, RequestOrigin(r))
	if ok, wait := s.registerLimiter.Allow(ip); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
		oauthErr(w, http.StatusTooManyRequests, "rate_limited", "Too many refused registrations. Try again later.")
		return
	}
	refuse := func(status int, code, description string) {
		s.registerLimiter.Fail(ip)
		oauthErr(w, status, code, description)
	}
	var body struct {
		ClientName   string   `json:"client_name"`
		RedirectURIs []string `json:"redirect_uris"`
		AuthMethod   string   `json:"token_endpoint_auth_method"`
		GrantTypes   []string `json:"grant_types"`
		ResponseType []string `json:"response_types"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRegisterBody)).Decode(&body); err != nil {
		refuse(http.StatusBadRequest, "invalid_client_metadata", "The body must be a JSON object under 32 KB.")
		return
	}
	grants := []string{"authorization_code", "refresh_token"}
	if body.AuthMethod != "" && body.AuthMethod != "none" ||
		slices.ContainsFunc(body.GrantTypes, func(g string) bool { return !slices.Contains(grants, g) }) ||
		slices.ContainsFunc(body.ResponseType, func(t string) bool { return t != "code" }) {
		refuse(http.StatusBadRequest, "invalid_client_metadata",
			"Only public clients using the authorization_code and refresh_token grants and the code response type are supported.")
		return
	}
	c, err := s.Grants.RegisterClient(r.Context(), body.ClientName, body.RedirectURIs)
	switch {
	case errors.Is(err, oauth.ErrBadRedirect):
		refuse(http.StatusBadRequest, "invalid_redirect_uri", "Send 1 to 20 absolute redirect_uris without fragments.")
		return
	case errors.Is(err, oauth.ErrTooManyClients):
		refuse(http.StatusServiceUnavailable, "temporarily_unavailable", "Too many clients are registered. Try again later.")
		return
	case err != nil:
		s.writeErr(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, map[string]any{
		"client_id":                  c.ID,
		"client_id_issued_at":        c.CreatedAt.Unix(),
		"client_name":                c.Name,
		"redirect_uris":              c.RedirectURIs,
		"token_endpoint_auth_method": "none",
		"grant_types":                grants,
		"response_types":             []string{"code"},
	})
}
