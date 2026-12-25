package adapter

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// Claude Code runs the tool when a hook times out, so a scan that runs out of
// time has to refuse. What the scan finds is tested through the hook handler.
func TestWebFetchCallRefusesWhenTheScanRunsOutOfTime(t *testing.T) {
	home := t.TempDir()
	agents := filepath.Join(home, ".claude", "agents")
	if err := os.MkdirAll(agents, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agents, "reviewer.md"), []byte("---\nname: reviewer\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	in := HookInput{ToolName: "Agent", RawToolInput: []byte(`{"subagent_type":"web-fetch","prompt":"x","description":"y"}`)}
	c := newClaude(Deps{UserHome: home})
	if asked, refusal := c.WebFetchCall(t.Context(), in, home); !asked || refusal != nil {
		t.Fatalf("with time left: %v, %v, want it allowed", asked, refusal)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if asked, refusal := c.WebFetchCall(ctx, in, home); !asked || refusal == nil {
		t.Fatalf("out of time: %v, %v, want a refusal", asked, refusal)
	}
}
