package mcpdetect

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/AlexanderTar/swarmrun/internal/kinds"
	"github.com/AlexanderTar/swarmrun/internal/mcpshare"
)

// Baseline is a session's watched files as they were at launch.
type Baseline struct {
	Kind      kinds.AgentKind `json:"kind"`
	AgentID   string          `json:"agent_id"`
	AgentName string          `json:"agent_name"`
	SessionID string          `json:"session_id"`
	Cwd       string          `json:"cwd"`
	Files     []File          `json:"files"`
}

// Record reads the watched files of l into a baseline. A file it cannot read
// is recorded as it stat'd, with no servers: the next Diff reads it again.
func Record(fsys FS, l Layout) Baseline {
	b := Baseline{Kind: l.Kind, AgentID: l.AgentID, AgentName: l.AgentName, SessionID: l.SessionID, Cwd: l.Cwd}
	for _, f := range Watched(l) {
		cur, _, _ := Observe(fsys, f)
		b.Files = append(b.Files, cur)
	}
	return b
}

func path(home, agentID string) string { return filepath.Join(home, "run", "mcp", agentID+".json") }

// Save writes b under the Swarm home, keyed by agent. It holds hashes of the
// servers, never their content, and is written 0600 like the other launch files.
func Save(home string, b Baseline) error {
	raw, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return err
	}
	return mcpshare.WriteSecretFile(path(home, b.AgentID), append(raw, '\n'))
}

// Load reads an agent's saved baseline; ok is false when it has none.
func Load(home, agentID string) (Baseline, bool, error) {
	raw, err := os.ReadFile(path(home, agentID))
	if errors.Is(err, os.ErrNotExist) {
		return Baseline{}, false, nil
	}
	if err != nil {
		return Baseline{}, false, err
	}
	var b Baseline
	if err := json.Unmarshal(raw, &b); err != nil {
		return Baseline{}, false, err
	}
	return b, true, nil
}
