package runtime

import (
	"context"
	"path/filepath"
	"strings"
	"sync"

	"github.com/AlexanderTar/swarmrun/internal/mcpdetect"
)

// mcpTrackers holds the one tracker of this Store: its mutex is the lock that
// serialises attribution on the files sessions share.
type mcpTrackers struct {
	once sync.Once
	t    *mcpdetect.Tracker
}

func (s *Store) mcpTracker() *mcpdetect.Tracker {
	s.mcp.once.Do(func() {
		var fsys mcpdetect.FS = mcpdetect.OS{}
		if s.MCPFS != nil {
			fsys = s.MCPFS
		}
		s.mcp.t = mcpdetect.NewTracker(fsys, s.Home)
	})
	return s.mcp.t
}

// mcpLayout locates one session's watched MCP files.
func (s *Store) mcpLayout(a Agent, sessionID, cwd string) mcpdetect.Layout {
	return mcpdetect.Layout{Kind: a.Kind, Home: s.Home, UserHome: s.UserHome,
		AgentID: a.ID, AgentName: a.Name, SessionID: sessionID, Cwd: cwd}
}

// recordMCPBaseline saves the state of the session's watched MCP files, taken
// right after the adapter wrote its launch config. Later diffs report only
// what is new against it. A failure is logged: detection never stops a launch.
func (s *Store) recordMCPBaseline(a Agent, sessionID, cwd string) {
	t := s.mcpTracker()
	b := mcpdetect.Record(t.FS, s.mcpLayout(a, sessionID, cwd))
	t.Rebase(b)
	if err := mcpdetect.Save(s.Home, b); err != nil {
		s.logf("mcp baseline for %s: %v", a.Name, err)
	}
}

// captureMCPAdds takes the servers the agent added to its own config since
// the last look. Codex and Grok rewrite their config wholesale at every launch
// and resume, so startSession runs it before the adapter does: an add made
// since the last turn end would otherwise be overwritten unseen.
func (s *Store) captureMCPAdds(ctx context.Context, a Agent) {
	adds, err := s.mcpTracker().Stop(a.ID)
	if err != nil {
		s.logf("mcp capture for %s: %v", a.Name, err)
	}
	s.handleMCPAdds(ctx, a.ID, adds)
}

// MCPToolBegin is a session's PreToolUse: a call whose text touches MCP config
// snapshots the shared files. text is the tool's command or input; cwd is where
// the tool runs.
func (s *Store) MCPToolBegin(ctx context.Context, sessionID, agentID, cwd, text string) {
	s.mcpTracker().Begin(sessionID, agentID, cwd, text)
}

// MCPToolEnd is the matching PostToolUse.
func (s *Store) MCPToolEnd(ctx context.Context, sessionID, agentID, text string) {
	adds, err := s.mcpTracker().End(sessionID, agentID, text)
	if err != nil {
		s.logf("mcp diff for %s: %v", agentID, err)
	}
	s.handleMCPAdds(ctx, agentID, adds)
}

// MCPTurnEnd is a session's Stop: the servers new in its own files.
func (s *Store) MCPTurnEnd(ctx context.Context, sessionID, agentID string) {
	adds, err := s.mcpTracker().Stop(agentID)
	if err != nil {
		s.logf("mcp diff for %s: %v", agentID, err)
	}
	s.handleMCPAdds(ctx, agentID, adds)
}

// sweepMCPAdds takes the adds of agents that ended without a last Stop (a
// crash, a kill), before reconcile reclaims their homes and launch dirs. An
// agent that is live, paused or interrupted is left to its hooks and to the
// capture at its resume; a finished agent's baseline is dropped once swept.
func (s *Store) sweepMCPAdds(ctx context.Context) {
	files, _ := filepath.Glob(filepath.Join(s.Home, "run", "mcp", "*.json"))
	if len(files) == 0 {
		return
	}
	resumable, err := s.queryIDs(ctx, `SELECT DISTINCT agent_id FROM sessions
		WHERE state NOT IN ('completed', 'failed', 'crashed', 'cancelled')`)
	if err != nil {
		s.logf("mcp sweep: list resumable agents: %v", err)
		return
	}
	live := make(map[string]bool, len(resumable))
	for _, id := range resumable {
		live[id] = true
	}
	for _, f := range files {
		id := strings.TrimSuffix(filepath.Base(f), ".json")
		if live[id] {
			continue
		}
		adds, err := s.mcpTracker().Stop(id)
		if err != nil {
			s.logf("mcp sweep for %s: %v", id, err)
		}
		s.handleMCPAdds(ctx, id, adds)
		s.mcpTracker().Drop(id)
	}
}

// handleMCPAdds routes servers an agent added to the share policy (mcpshare.go).
func (s *Store) handleMCPAdds(ctx context.Context, agentID string, adds []mcpdetect.Added) {
	if len(adds) == 0 {
		return
	}
	a, err := s.agentByID(ctx, agentID)
	if err != nil {
		s.logf("mcp adds of %s: %v", agentID, err)
		return
	}
	if s.MCPAdds != nil {
		s.MCPAdds(ctx, a, adds)
		return
	}
	s.shareMCPAdds(ctx, a, adds)
}
