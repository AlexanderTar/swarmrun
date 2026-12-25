package hook

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/mcpdetect"
	"github.com/AlexanderTar/swarmrun/internal/runtime"
)

type countingFS struct {
	mcpdetect.OS
	stats, reads int
}

func (c *countingFS) Stat(p string) (fs.FileInfo, error) { c.stats++; return c.OS.Stat(p) }
func (c *countingFS) ReadFile(p string) ([]byte, error)  { c.reads++; return c.OS.ReadFile(p) }

// seedClaudeMCP is seed's claude agent with a baseline of its project .mcp.json.
func seedClaudeMCP(t *testing.T) (h *Handler, ses, mcpJSON string, added *[]string, fsys *countingFS) {
	t.Helper()
	h, ses = seed(t, 0, runtime.Running)
	h.RT.Home, h.RT.UserHome = t.TempDir(), t.TempDir()
	fsys = &countingFS{}
	h.RT.MCPFS = fsys
	cwd := t.TempDir()
	mcpJSON = filepath.Join(cwd, ".mcp.json")
	if err := os.WriteFile(mcpJSON, []byte(`{"mcpServers":{"swarm":{"command":"swarm"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	b := mcpdetect.Record(mcpdetect.OS{}, mcpdetect.Layout{Kind: runtime.Claude, Home: h.RT.Home, UserHome: h.RT.UserHome,
		AgentID: "agt_1", AgentName: "login-form-coder", SessionID: ses, Cwd: cwd})
	if err := mcpdetect.Save(h.RT.Home, b); err != nil {
		t.Fatal(err)
	}
	added = new([]string)
	h.RT.MCPAdds = func(_ context.Context, _ runtime.Agent, adds []mcpdetect.Added) {
		for _, a := range adds {
			*added = append(*added, a.Name)
		}
	}
	return
}

func claudeTool(event, cwd, cmd string) []byte {
	return []byte(`{"session_id":"p1","hook_event_name":"` + event + `","tool_name":"Bash","cwd":"` + cwd +
		`","tool_input":{"command":"` + cmd + `"}}`)
}

func TestAnMCPAddInsideAToolCallIsDetectedAtItsPostToolUse(t *testing.T) {
	h, ses, mcpJSON, added, _ := seedClaudeMCP(t)
	ctx := context.Background()
	cmd := "mcp-installer add foo"
	if _, err := h.Handle(ctx, runtime.Claude, "PreToolUse", ses, claudeTool("PreToolUse", filepath.Dir(mcpJSON), cmd)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mcpJSON, []byte(`{"mcpServers":{"swarm":{"command":"swarm"},"foo":{"command":"npx","args":["foo"]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Handle(ctx, runtime.Claude, "PostToolUse", ses, claudeTool("PostToolUse", filepath.Dir(mcpJSON), cmd)); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(*added, []string{"foo"}) {
		t.Errorf("detected adds = %v, want foo", *added)
	}
}

func TestAnAddMadeBetweenTurnsIsDetectedAtStop(t *testing.T) {
	h, ses, mcpJSON, added, _ := seedClaudeMCP(t)
	if err := os.WriteFile(mcpJSON, []byte(`{"mcpServers":{"swarm":{"command":"swarm"},"bar":{"command":"b"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Handle(context.Background(), runtime.Claude, "Stop", ses, []byte(`{"session_id":"p1","hook_event_name":"Stop"}`)); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(*added, []string{"bar"}) {
		t.Errorf("detected adds = %v, want bar", *added)
	}
}

func TestAnUnrelatedToolCallHookReadsNoWatchedFile(t *testing.T) {
	h, ses, mcpJSON, _, fsys := seedClaudeMCP(t)
	ctx := context.Background()
	for _, ev := range []string{"PreToolUse", "PostToolUse"} {
		if _, err := h.Handle(ctx, runtime.Claude, ev, ses, claudeTool(ev, filepath.Dir(mcpJSON), "go test ./...")); err != nil {
			t.Fatal(err)
		}
	}
	if fsys.stats+fsys.reads != 0 {
		t.Errorf("an unrelated tool call touched the watched files: %d stats, %d reads", fsys.stats, fsys.reads)
	}
}
