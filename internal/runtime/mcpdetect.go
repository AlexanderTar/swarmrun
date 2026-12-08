package runtime

import (
	"github.com/AlexanderTar/swarmrun/internal/mcpdetect"
)

// mcpLayout locates one session's watched MCP files.
func (s *Store) mcpLayout(a Agent, sessionID, cwd string) mcpdetect.Layout {
	return mcpdetect.Layout{Kind: a.Kind, Home: s.Home, UserHome: s.UserHome,
		AgentID: a.ID, AgentName: a.Name, SessionID: sessionID, Cwd: cwd}
}

// recordMCPBaseline saves the state of the session's watched MCP files, taken
// right after the adapter wrote its launch config. Later diffs report only
// what is new against it. A failure is logged: detection never stops a launch.
func (s *Store) recordMCPBaseline(a Agent, sessionID, cwd string) {
	b := mcpdetect.Record(mcpdetect.OS{}, s.mcpLayout(a, sessionID, cwd))
	if err := mcpdetect.Save(s.Home, b); err != nil {
		s.logf("mcp baseline for %s: %v", a.Name, err)
	}
}
