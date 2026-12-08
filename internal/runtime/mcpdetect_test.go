package runtime

import (
	"context"
	"os"
	"path/filepath"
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
