package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"

	"github.com/AlexanderTar/swarmrun/internal/oauth"
)

// authorizePage serves the board, which draws the sign-in and consent screens.
// The page must never sit in a frame, or a hostile site could click Allow for
// the user.
func (s *Server) authorizePage(w http.ResponseWriter, r *http.Request) {
	if s.Web == nil {
		oauthErr(w, http.StatusNotFound, "not_found", "The board isn't built yet.")
		return
	}
	w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
	w.Header().Set("X-Frame-Options", "DENY")
	s.Web.ServeHTTP(w, r)
}

// checkAuthorize validates a request against the registered client and this
// daemon's MCP URL, and answers the failure itself. An invalid client or
// redirect is never a redirect: there is nowhere safe to send the user.
func (s *Server) checkAuthorize(w http.ResponseWriter, r *http.Request, req oauth.AuthorizeRequest) (oauth.Client, bool) {
	base, ok := s.issuer(r)
	if !ok {
		oauthErr(w, http.StatusNotFound, "not_found", "Remote access isn't set up.")
		return oauth.Client{}, false
	}
	c, err := s.Grants.CheckAuthorize(r.Context(), req, base+mcpPath)
	switch {
	case errors.Is(err, oauth.ErrUnknownClient):
		oauthErr(w, http.StatusBadRequest, "invalid_client", "This assistant isn't registered. Connect it again from its own settings.")
	case errors.Is(err, oauth.ErrRedirectMismatch):
		oauthErr(w, http.StatusBadRequest, "invalid_redirect", "The assistant asked to return somewhere it didn't register.")
	case errors.Is(err, oauth.ErrInvalidRequest):
		oauthErr(w, http.StatusBadRequest, "invalid_request", err.Error())
	case err != nil:
		s.writeErr(w, err)
	default:
		return c, true
	}
	return oauth.Client{}, false
}

// authorizeInfo tells the board who is asking and where the user goes back to.
// It needs no login: the sign-in screen names the assistant too.
func (s *Server) authorizeInfo(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	c, ok := s.checkAuthorize(w, r, oauth.AuthorizeRequest{ClientID: q.Get("client_id"), RedirectURI: q.Get("redirect_uri"),
		ResponseType: q.Get("response_type"), CodeChallenge: q.Get("code_challenge"),
		CodeChallengeMethod: q.Get("code_challenge_method"), Resource: q.Get("resource")})
	if !ok {
		return
	}
	host, note := oauth.RedirectHost(q.Get("redirect_uri"))
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"client_name": c.Name, "redirect_host": host, "redirect_host_note": note,
		"scopes": oauth.DefaultScopes()})
}

// redirectWith adds query parameters to a validated redirect URI, keeping the ones it has.
func redirectWith(base string, kv ...string) string {
	u, err := url.Parse(base)
	if err != nil {
		return base
	}
	q := u.Query()
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] != "" {
			q.Set(kv[i], kv[i+1])
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}

const maxDecisionBody = 32 << 10

// authorizeDecision is the user's Allow or Deny. It answers with the URL the
// board then sends the browser to, so a custom-scheme return works too. It
// needs the board's login cookie from the same origin: a daemon token or a
// cross-site form can't grant an assistant access.
func (s *Server) authorizeDecision(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.cookieSession(r); !ok {
		oauthErr(w, http.StatusUnauthorized, "login_required", "Sign in to Swarm first.")
		return
	}
	if !sameOrigin(r) {
		oauthErr(w, http.StatusForbidden, "forbidden", "Cross-origin request refused.")
		return
	}
	var raw struct {
		ClientID            string   `json:"client_id"`
		RedirectURI         string   `json:"redirect_uri"`
		ResponseType        string   `json:"response_type"`
		CodeChallenge       string   `json:"code_challenge"`
		CodeChallengeMethod string   `json:"code_challenge_method"`
		Resource            string   `json:"resource"`
		State               string   `json:"state"`
		Allow               bool     `json:"allow"`
		Scopes              []string `json:"scopes"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxDecisionBody)).Decode(&raw); err != nil {
		oauthErr(w, http.StatusBadRequest, "invalid_request", "The body must be a JSON object under 32 KB.")
		return
	}
	req := oauth.AuthorizeRequest{ClientID: raw.ClientID, RedirectURI: raw.RedirectURI, ResponseType: raw.ResponseType,
		CodeChallenge: raw.CodeChallenge, CodeChallengeMethod: raw.CodeChallengeMethod, Resource: raw.Resource}
	c, ok := s.checkAuthorize(w, r, req)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if !raw.Allow {
		writeJSON(w, http.StatusOK, map[string]string{"redirect": redirectWith(req.RedirectURI, "error", "access_denied", "state", raw.State)})
		return
	}
	scopes, err := oauth.NormalizeScopes(raw.Scopes)
	if err != nil {
		oauthErr(w, http.StatusBadRequest, "invalid_scope", "Unknown permission. Use read, write, control, approve or admin.")
		return
	}
	g, err := s.Grants.CreateGrant(r.Context(), c.ID, c.Name, scopes)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	code, err := s.Grants.CreateCode(r.Context(), oauth.Code{GrantID: g.ID, ClientID: c.ID, RedirectURI: req.RedirectURI,
		CodeChallenge: req.CodeChallenge, Resource: req.Resource})
	if err != nil {
		s.Grants.RevokeGrant(r.Context(), g.ID) // don't leave a connected assistant that has no way in
		s.writeErr(w, err)
		return
	}
	s.grantsChanged(r)
	writeJSON(w, http.StatusOK, map[string]string{"redirect": redirectWith(req.RedirectURI, "code", code, "state", raw.State)})
}
