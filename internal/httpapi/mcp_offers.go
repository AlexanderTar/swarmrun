package httpapi

import (
	"errors"
	"net/http"

	"github.com/AlexanderTar/swarmrun/internal/mcpshare"
)

func (s *Server) mcpOfferRoutes() []route {
	return []route{{"POST", "/api/mcp/offers", authDaemon, s.offerMCP}}
}

// offerMCP is `swarm mcp add` run inside an agent session. A worker's server
// becomes an mcp_share request for the user to approve; offered false tells
// the CLI that the session is a top-level orchestrator's, which stores the
// server itself. The server's secrets travel only on this loopback call and
// wait in the offer's 0600 file.
func (s *Server) offerMCP(w http.ResponseWriter, r *http.Request) {
	if s.rtNotWired(w) {
		return
	}
	ses := r.Header.Get(sessionHeader)
	if ses == "" {
		s.writeErr(w, apiErr(http.StatusBadRequest, "bad_request", "The X-Swarm-Session header is required."))
		return
	}
	var sv mcpshare.Server
	if err := readJSON(r, &sv); err != nil {
		s.writeErr(w, err)
		return
	}
	offered, err := s.RT.OfferMCPFromSession(r.Context(), ses, sv)
	switch {
	case errors.Is(err, mcpshare.ErrExists):
		s.writeErr(w, apiErr(http.StatusConflict, "conflict", sv.Name+" is already shared."))
	case errors.Is(err, mcpshare.ErrInvalid), errors.Is(err, mcpshare.ErrReservedName):
		s.writeErr(w, apiErr(http.StatusBadRequest, "bad_request", err.Error()))
	case err != nil:
		s.writeErr(w, err)
	default:
		writeJSON(w, http.StatusOK, map[string]bool{"offered": offered})
	}
}
