package runtime

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/adapter"
	"github.com/AlexanderTar/swarmrun/internal/execx"
	"github.com/AlexanderTar/swarmrun/internal/mcpdetect"
	"github.com/AlexanderTar/swarmrun/internal/mcpshare"
)

// realConfigAdapter is the fake adapter with Launch and Resume handed to a
// real kind's adapter, so a session start writes that kind's real config files.
type realConfigAdapter struct {
	*adapter.Fake
	real adapter.Adapter
	kind AgentKind
}

func (r *realConfigAdapter) Kind() AgentKind                               { return r.kind }
func (r *realConfigAdapter) Launch(s adapter.Spec) (adapter.Launch, error) { return r.real.Launch(s) }
func (r *realConfigAdapter) Resume(s adapter.Spec) (adapter.Launch, error) { return r.real.Resume(s) }

// newRealConfigStore is a Store whose Codex agents write Codex's real
// config.toml at launch, with one shared server in the store.
func newRealConfigStore(t *testing.T) (*Store, *fakeTmux) {
	t.Helper()
	s, tm := newStoreWithFallback(t)
	// a short home: Codex refuses a CODEX_HOME whose socket path is too long
	home, err := os.MkdirTemp("/tmp", "sw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	s.Home = home
	s.UserHome = t.TempDir()
	deps := adapter.Deps{Home: home, UserHome: s.UserHome, Bin: "/usr/local/bin/swarm",
		Run: (&execx.Fake{}).Runner(), Log: func(string, ...any) {}}
	real, err := adapter.New(Codex, deps)
	if err != nil {
		t.Fatal(err)
	}
	s.Adapters[Codex] = &realConfigAdapter{Fake: s.Adapters[Fake].(*adapter.Fake), real: real, kind: Codex}
	if err := mcpshare.Open(home).Put(mcpshare.Server{Name: "files", Transport: "stdio", Command: "npx", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	return s, tm
}

func startCodexOrchestrator(t *testing.T, s *Store) Agent {
	t.Helper()
	seedEpicWithTask(t, s)
	orch, _, err := s.StartOrchestrator(context.Background(), OrchestratorInput{ItemKey: "EPIC-1", Kind: Codex, Model: "gpt-6-astra"})
	if err != nil {
		t.Fatal(err)
	}
	return orch
}

func TestSessionStartRecordsTheMCPBaseline(t *testing.T) {
	t.Parallel()
	s, _ := newRealConfigStore(t)
	orch := startCodexOrchestrator(t, s)

	b, ok, err := mcpdetect.Load(s.Home, orch.ID)
	if err != nil || !ok {
		t.Fatalf("no baseline saved for the launched agent: ok=%v err=%v", ok, err)
	}
	cfg := filepath.Join(adapter.CodexHomeDir(s.Home, orch.ID), "config.toml")
	var found bool
	for _, f := range b.Files {
		if f.Path == cfg && f.Servers["files"] != "" && f.Hash != "" && f.Size > 0 {
			found = true
		}
	}
	if !found {
		t.Errorf("the baseline lacks codex's config.toml with the shared server: %+v", b.Files)
	}
	ses, err := s.LatestSession(context.Background(), orch.ID)
	if err != nil || b.SessionID != ses.ID {
		t.Errorf("baseline session = %q, want the launched session %q (%v)", b.SessionID, ses.ID, err)
	}
}

// addToCodexConfig adds a server to the agent's own config.toml, as `codex mcp add` would.
func addToCodexConfig(t *testing.T, s *Store, agentID, name string) string {
	t.Helper()
	cfg := filepath.Join(adapter.CodexHomeDir(s.Home, agentID), "config.toml")
	raw, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	raw = append(raw, []byte("\n[mcp_servers."+name+"]\ncommand = \"added-cmd\"\n")...)
	if err := os.WriteFile(cfg, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return cfg
}

// collectMCPAdds routes the adds the runtime detects into a slice.
func collectMCPAdds(s *Store) *[]string {
	var got []string
	s.MCPAdds = func(_ context.Context, _ Agent, adds []mcpdetect.Added) {
		for _, a := range adds {
			got = append(got, a.Name)
		}
	}
	return &got
}

func TestResumeCapturesAServerCodexAddedBeforeItsConfigIsRewritten(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := newRealConfigStore(t)
	orch := startCodexOrchestrator(t, s)
	got := collectMCPAdds(s)
	cfg := addToCodexConfig(t, s, orch.ID, "added-srv")

	ses, err := s.LatestSession(ctx, orch.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.startSession(ctx, orch, ses.Attempt, ses.Generation+1, true, "prov-1", ""); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(*got, []string{"added-srv"}) {
		t.Errorf("detected adds = %v, want added-srv captured at the resume", *got)
	}
	raw, _ := os.ReadFile(cfg)
	if strings.Contains(string(raw), "added-srv") {
		t.Fatal("the resume did not rewrite config.toml, so this test no longer proves the capture came first")
	}
	// the rewritten config is the new baseline: another look finds nothing
	*got = nil
	if _, err := s.mcpTracker().Stop(orch.ID); err != nil || len(*got) != 0 {
		t.Errorf("after the resume Stop found %v (%v)", *got, err)
	}
}

func TestTurnEndCapturesACodexAdd(t *testing.T) {
	t.Parallel()
	s, _ := newRealConfigStore(t)
	orch := startCodexOrchestrator(t, s)
	got := collectMCPAdds(s)
	addToCodexConfig(t, s, orch.ID, "added-srv")
	ses, _ := s.LatestSession(context.Background(), orch.ID)

	s.MCPTurnEnd(context.Background(), ses.ID, orch.ID)
	if !slices.Equal(*got, []string{"added-srv"}) {
		t.Errorf("detected adds = %v, want added-srv", *got)
	}
}

func TestSweepBeforeReclaimCapturesALateAddOfAFinishedAgent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := newRealConfigStore(t)
	orch := startCodexOrchestrator(t, s)
	got := collectMCPAdds(s)
	// the agent exits without a last Stop hook, and its home is reclaimed
	if _, err := s.DB.ExecContext(ctx, `UPDATE sessions SET state = 'crashed' WHERE agent_id = ?`, orch.ID); err != nil {
		t.Fatal(err)
	}
	addToCodexConfig(t, s, orch.ID, "late-srv")

	s.sweepMCPAdds(ctx)
	if !slices.Equal(*got, []string{"late-srv"}) {
		t.Errorf("sweep found %v, want late-srv", *got)
	}
	*got = nil
	s.sweepMCPAdds(ctx)
	if len(*got) != 0 {
		t.Errorf("a second sweep found %v again", *got)
	}
	if _, ok, _ := mcpdetect.Load(s.Home, orch.ID); ok {
		t.Error("the baseline of a finished agent was kept after its sweep")
	}
}

func TestSweepLeavesALiveAgentToItsHooks(t *testing.T) {
	t.Parallel()
	s, _ := newRealConfigStore(t)
	orch := startCodexOrchestrator(t, s)
	got := collectMCPAdds(s)
	addToCodexConfig(t, s, orch.ID, "live-srv")

	s.sweepMCPAdds(context.Background())
	if len(*got) != 0 {
		t.Errorf("the sweep took a live agent's add: %v", *got)
	}
	if _, ok, _ := mcpdetect.Load(s.Home, orch.ID); !ok {
		t.Error("a live agent's baseline was dropped")
	}
}

func TestAnUnrelatedToolCallReadsNoMCPFile(t *testing.T) {
	t.Parallel()
	s, _ := newRealConfigStore(t)
	orch := startCodexOrchestrator(t, s)
	ses, _ := s.LatestSession(context.Background(), orch.ID)
	fsys := &countingMCPFS{}
	s.MCPFS = fsys

	s.MCPToolBegin(context.Background(), ses.ID, orch.ID, "/work", "go test ./...")
	s.MCPToolEnd(context.Background(), ses.ID, orch.ID, "go test ./...")
	if fsys.reads+fsys.stats != 0 {
		t.Errorf("an unrelated tool call touched the watched files: %d stats, %d reads", fsys.stats, fsys.reads)
	}
}

type countingMCPFS struct {
	mcpdetect.OS
	stats, reads int
}

func (c *countingMCPFS) Stat(p string) (fs.FileInfo, error) { c.stats++; return c.OS.Stat(p) }
func (c *countingMCPFS) ReadFile(p string) ([]byte, error)  { c.reads++; return c.OS.ReadFile(p) }
