package httpapi

import "net/http"

// sessionWorkspaceWire is one row of GET /api/sessions/workspaces: an agent and
// the work dir of its latest session.
type sessionWorkspaceWire struct {
	Agent        string `json:"agent"`
	Kind         string `json:"kind"`
	AgentState   string `json:"agent_state"`
	SessionState string `json:"session_state"`
	Cwd          string `json:"cwd"`
}

// sessionWorkspaces is what swarm doctor and swarm install need to judge the
// trust entries in ~/.claude.json: every Claude agent's latest session, and
// every unfinished agent's of any kind, whose work dir is still in use. It is
// one query whatever the history (docs/api-state.md), and one statement, so all
// rows are from the same moment.
func (s *Server) sessionWorkspaces(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.QueryContext(r.Context(), `SELECT a.name, a.kind, a.state, ses.state, ses.cwd
		FROM agents a JOIN sessions ses ON ses.id =
			(SELECT id FROM sessions WHERE agent_id = a.id ORDER BY generation DESC LIMIT 1)
		WHERE a.kind = 'claude' OR a.state NOT IN ('finished', 'acknowledged')`)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	defer rows.Close()
	out := []sessionWorkspaceWire{}
	for rows.Next() {
		var v sessionWorkspaceWire
		if err := rows.Scan(&v.Agent, &v.Kind, &v.AgentState, &v.SessionState, &v.Cwd); err != nil {
			s.writeErr(w, err)
			return
		}
		out = append(out, v)
	}
	// A list cut short could hide a work dir that is still in use.
	if err := rows.Err(); err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
