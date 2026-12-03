package httpapi

import (
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/AlexanderTar/swarmrun/internal/oauth"
)

const maxTokenBody = 16 << 10

// token is the OAuth token endpoint (RFC 6749 section 3.2) for public clients:
// authorization_code with PKCE, and refresh_token with rotation. The request
// is form-encoded, as Claude and the MCP SDKs send it. Failed attempts count
// against the caller's IP.
func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r, RequestOrigin(r))
	if ok, wait := s.tokenLimiter.Allow(ip); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
		oauthErr(w, http.StatusTooManyRequests, "rate_limited", "Too many failed attempts. Try again later.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxTokenBody)
	if err := r.ParseForm(); err != nil {
		oauthErr(w, http.StatusBadRequest, "invalid_request", "Send the request form-encoded.")
		return
	}
	form := r.PostForm // never the query string: a secret there would end up in logs
	clientID, grantType := form.Get("client_id"), form.Get("grant_type")
	required := map[string][]string{"authorization_code": {"code"}, "refresh_token": {"refresh_token"}}
	need, known := required[grantType]
	switch {
	case grantType == "" || clientID == "":
		oauthErr(w, http.StatusBadRequest, "invalid_request", "grant_type and client_id are required, form-encoded.")
		return
	case !known:
		oauthErr(w, http.StatusBadRequest, "unsupported_grant_type", "Use authorization_code or refresh_token.")
		return
	case form.Get(need[0]) == "":
		oauthErr(w, http.StatusBadRequest, "invalid_request", need[0]+" is required.")
		return
	}
	fail := func(code, description string) {
		s.tokenLimiter.Fail(ip)
		oauthErr(w, http.StatusBadRequest, code, description)
	}
	if _, err := s.Grants.Client(r.Context(), clientID); errors.Is(err, oauth.ErrNotFound) {
		fail("invalid_client", "This client isn't registered.")
		return
	} else if err != nil {
		s.writeErr(w, err)
		return
	}
	var pair oauth.TokenPair
	var err error
	if grantType == "refresh_token" {
		pair, err = s.Grants.Refresh(r.Context(), form.Get("refresh_token"), clientID)
	} else {
		pair, err = s.Grants.ExchangeCode(r.Context(), form.Get("code"), clientID, form.Get("redirect_uri"), form.Get("code_verifier"))
	}
	switch {
	case errors.Is(err, oauth.ErrInvalidGrant):
		fail("invalid_grant", "The code or refresh token is invalid, expired or already used.")
		return
	case err != nil:
		s.writeErr(w, err)
		return
	}
	s.tokenLimiter.Success(ip)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token":  pair.AccessToken,
		"token_type":    "Bearer",
		"expires_in":    int(math.Round(pair.ExpiresAt.Sub(s.Now()).Seconds())),
		"refresh_token": pair.RefreshToken,
		"scope":         strings.Join(pair.Scopes, " "),
	})
}
