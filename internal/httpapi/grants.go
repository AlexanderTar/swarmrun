package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/events"
	"github.com/AlexanderTar/swarmrun/internal/oauth"
)

var errNoGrant = apiErr(http.StatusNotFound, "not_found", "No such grant.")

// grantRoutes manage connected assistants and personal access tokens. All use
// authDaemon: the daemon token on this Mac, the board cookie from lan and
// tunnel. An assistant token is neither, so it never reaches them. Creating a
// token is further limited to this Mac in createGrant.
func (s *Server) grantRoutes() []route {
	return []route{
		{"GET", "/api/auth/grants", authDaemon, s.listGrants},
		{"POST", "/api/auth/grants", authDaemon, s.createGrant},
		{"DELETE", "/api/auth/grants/{id}", authDaemon, s.revokeGrant},
		// PATCH accepts the cookie remotely and the daemon token locally: the local board needs it too.
		{"PATCH", "/api/auth/grants/{id}", authDaemon, s.patchGrant},
	}
}

type grantView struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Kind             string   `json:"kind"`
	ClientName       string   `json:"client_name,omitempty"`
	Scopes           []string `json:"scopes"`
	CreatedAt        int64    `json:"created_at"`
	LastUsedAt       *int64   `json:"last_used_at"`
	ExpiresAt        *int64   `json:"expires_at"`
	LastRedirectHost string   `json:"last_redirect_host"`
}

func optMillis(t time.Time) *int64 {
	if t.IsZero() {
		return nil
	}
	ms := t.UnixMilli()
	return &ms
}

func viewOf(g oauth.Grant) grantView {
	return grantView{ID: g.ID, Name: g.Name, Kind: g.Kind, ClientName: g.ClientName, Scopes: g.Scopes,
		CreatedAt: g.CreatedAt.UnixMilli(), LastUsedAt: optMillis(g.LastUsedAt), ExpiresAt: optMillis(g.ExpiresAt),
		LastRedirectHost: g.LastRedirectHost}
}

// grantsChanged tells every open board that the list of grants changed, so a list or count it
// holds is read again. A failed publish only costs freshness, never the change itself.
func (s *Server) grantsChanged(r *http.Request) {
	if s.Events == nil {
		return
	}
	if _, err := s.Events.Publish(context.WithoutCancel(r.Context()), events.GrantsChanged, map[string]any{}); err != nil {
		s.Log("httpapi: publish %s: %v", events.GrantsChanged, err)
	}
}

func (s *Server) listGrants(w http.ResponseWriter, r *http.Request) {
	gs, err := s.Grants.ListGrants(r.Context())
	if err != nil {
		s.writeErr(w, err)
		return
	}
	out := make([]grantView, 0, len(gs))
	for _, g := range gs {
		out = append(out, viewOf(g))
	}
	writeJSON(w, http.StatusOK, map[string]any{"grants": out})
}

// grantErr maps the store's validation errors to 400s.
func grantErr(err error) error {
	switch {
	case errors.Is(err, oauth.ErrBadScope):
		return apiErr(http.StatusBadRequest, "bad_request", "Unknown permission. Use read, write, control, approve or admin.")
	case errors.Is(err, oauth.ErrTTL):
		return apiErr(http.StatusBadRequest, "bad_request", "The expiry must be between 1 second and 1 year.")
	case errors.Is(err, oauth.ErrNotFound):
		return errNoGrant
	}
	return err
}

func (s *Server) createGrant(w http.ResponseWriter, r *http.Request) {
	if RequestOrigin(r) != OriginLocal { // a stolen cookie must not mint a long-lived token
		s.writeErr(w, apiErr(http.StatusNotFound, "not_found", "Unknown API route."))
		return
	}
	var body struct {
		Name       string   `json:"name"`
		Scopes     []string `json:"scopes"`
		TTLSeconds int64    `json:"ttl_seconds"`
	}
	if err := readJSON(r, &body); err != nil {
		s.writeErr(w, err)
		return
	}
	if strings.TrimSpace(body.Name) == "" {
		s.writeErr(w, apiErr(http.StatusBadRequest, "bad_request", "A name is required."))
		return
	}
	ttl := time.Duration(body.TTLSeconds) * time.Second
	if body.TTLSeconds < 0 || body.TTLSeconds > int64(oauth.MaxPATTTL/time.Second) {
		ttl = -1 // out of range; the store refuses it
	}
	g, token, err := s.Grants.CreatePAT(r.Context(), body.Name, body.Scopes, ttl)
	if err != nil {
		s.writeErr(w, grantErr(err))
		return
	}
	s.grantsChanged(r)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, map[string]any{"grant": viewOf(g), "token": token})
}

func (s *Server) revokeGrant(w http.ResponseWriter, r *http.Request) {
	ok, err := s.Grants.RevokeGrant(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if !ok {
		s.writeErr(w, errNoGrant)
		return
	}
	s.grantsChanged(r)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) patchGrant(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Scopes []string `json:"scopes"`
	}
	if err := readJSON(r, &body); err != nil {
		s.writeErr(w, err)
		return
	}
	id := r.PathValue("id")
	if err := s.Grants.UpdateScopes(r.Context(), id, body.Scopes); err != nil {
		s.writeErr(w, grantErr(err))
		return
	}
	s.grantsChanged(r)
	scopes, _ := oauth.NormalizeScopes(body.Scopes)
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "scopes": scopes})
}
