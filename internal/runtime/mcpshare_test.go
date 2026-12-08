package runtime

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/adapter"
	"github.com/AlexanderTar/swarmrun/internal/mcpdetect"
	"github.com/AlexanderTar/swarmrun/internal/mcpshare"
)

const addedSecret = "added-secret-3e7b9d"

// addSecretServerToCodexConfig is what `codex mcp add` leaves: a stdio server whose env holds a token.
func addSecretServerToCodexConfig(t *testing.T, s *Store, agentID, name string) {
	t.Helper()
	cfg := filepath.Join(adapter.CodexHomeDir(s.Home, agentID), "config.toml")
	raw, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	raw = append(raw, []byte("\n[mcp_servers."+name+"]\ncommand = \"added-cmd\"\nargs = [\"--flag\"]\n[mcp_servers."+name+".env]\nAPI_TOKEN = \""+addedSecret+"\"\n")...)
	if err := os.WriteFile(cfg, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func startCodexWorker(t *testing.T, s *Store, parent Agent) Agent {
	t.Helper()
	w, _, err := s.Spawn(context.Background(), SpawnInput{ItemKey: "TASK-1", Role: RoleCoder, Kind: Codex, Model: "gpt-6-astra",
		Name: "mcp-worker", ParentAgentID: parent.ID, Brief: BriefInput{Objective: "build it"}})
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func openShareRequests(t *testing.T, s *Store) []RequestWire {
	t.Helper()
	rows, err := s.DB.QueryContext(context.Background(), `SELECT id FROM requests WHERE kind = 'mcp_share' AND state = 'open' ORDER BY created_at, id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []RequestWire
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		w, err := s.RequestWireByID(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, w)
	}
	return out
}

// assertNoSecretOutsideTheSecretsFile fails when the add's token is in the
// shared list, a request, a notification or anywhere else but secrets.json
// and the 0600 offer file.
func assertNoSecretOutsideTheSecretsFile(t *testing.T, s *Store) {
	t.Helper()
	servers, _ := os.ReadFile(filepath.Join(s.Home, "mcp", "servers.json"))
	if strings.Contains(string(servers), addedSecret) {
		t.Error("servers.json holds the secret")
	}
	var dump string
	rows, _ := s.DB.QueryContext(context.Background(), `SELECT prompt || COALESCE(binding_json,'') FROM requests`)
	for rows.Next() {
		var x string
		_ = rows.Scan(&x)
		dump += x
	}
	rows.Close()
	if strings.Contains(dump, addedSecret) {
		t.Error("a request holds the secret")
	}
	for _, n := range s.Notify.(*fakeNotifier).raised {
		for _, v := range n.Args {
			if strings.Contains(v, addedSecret) {
				t.Errorf("notification %s holds the secret", n.Kind)
			}
		}
	}
}

func TestTopLevelOrchestratorsAddIsStoredWithOneNotification(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := newRealConfigStore(t)
	orch := startCodexOrchestrator(t, s)
	ses, _ := s.LatestSession(ctx, orch.ID)
	addSecretServerToCodexConfig(t, s, orch.ID, "added-srv")

	s.MCPTurnEnd(ctx, ses.ID, orch.ID)
	s.MCPTurnEnd(ctx, ses.ID, orch.ID) // the next turn finds nothing new

	got, err := mcpshare.Open(s.Home).Get("added-srv")
	if err != nil {
		t.Fatalf("the orchestrator's add was not stored: %v", err)
	}
	if got.Source.Kind != "detected" || got.Source.Agent != orch.Name || got.Command != "added-cmd" || !got.Enabled {
		t.Errorf("stored server = %+v", got)
	}
	if got.Env["API_TOKEN"] != "${secret:added-srv/API_TOKEN}" {
		t.Errorf("the token is not a reference to secrets.json: %q", got.Env["API_TOKEN"])
	}
	res, _ := mcpshare.Open(s.Home).Resolve(got)
	if res.Env["API_TOKEN"] != addedSecret {
		t.Errorf("secrets.json lost the token: %q", res.Env["API_TOKEN"])
	}
	if n := notifiedCount(s, "mcp.shared"); n != 1 {
		t.Fatalf("mcp.shared notifications = %d, want exactly one", n)
	}
	if in := notified(t, s, "mcp.shared"); in.Args["server"] != "added-srv" {
		t.Errorf("notification args = %v, want the server's name", in.Args)
	}
	if open := openShareRequests(t, s); len(open) != 0 {
		t.Errorf("a top-level add opened %d share requests", len(open))
	}
	assertNoSecretOutsideTheSecretsFile(t, s)
}

func TestWorkersAddOpensAnOfferAndApprovingStoresIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := newRealConfigStore(t)
	s.RegisterRequestHandler(KindMCPShare, MCPShareHandler(s.Home))
	orch := startCodexOrchestrator(t, s)
	w := startCodexWorker(t, s, orch)
	ses, _ := s.LatestSession(ctx, w.ID)
	addSecretServerToCodexConfig(t, s, w.ID, "added-srv")

	s.MCPTurnEnd(ctx, ses.ID, w.ID)

	if _, err := mcpshare.Open(s.Home).Get("added-srv"); err == nil {
		t.Fatal("a worker's add was stored without approval")
	}
	open := openShareRequests(t, s)
	if len(open) != 1 || open[0].ItemKey != "" || !strings.Contains(open[0].Prompt, "added-srv") || !strings.Contains(open[0].Prompt, w.Name) {
		t.Fatalf("open share requests = %+v, want one with no item naming the server and the worker", open)
	}
	if in := notified(t, s, "mcp.offered"); in.RequestID != open[0].ID || in.Args["server"] != "added-srv" {
		t.Errorf("offer notification = %+v", in)
	}
	if n := notifiedCount(s, "mcp.shared"); n != 0 {
		t.Errorf("a worker's add raised %d mcp.shared notifications", n)
	}
	assertNoSecretOutsideTheSecretsFile(t, s)

	if _, err := s.Approve(ctx, open[0].ID, ApproveInput{Via: "board"}); err != nil {
		t.Fatal(err)
	}
	got, err := mcpshare.Open(s.Home).Get("added-srv")
	if err != nil || got.Source.Agent != w.Name {
		t.Fatalf("approved offer: %+v, %v; want the server stored with the worker as its source", got, err)
	}
	res, _ := mcpshare.Open(s.Home).Resolve(got)
	if res.Env["API_TOKEN"] != addedSecret {
		t.Errorf("the approved server lost its token: %q", res.Env["API_TOKEN"])
	}
	if left, _ := filepath.Glob(filepath.Join(s.Home, "mcp", "offers", "*")); len(left) != 0 {
		t.Errorf("the offer file stays after approval: %v", left)
	}
	assertNoSecretOutsideTheSecretsFile(t, s)
}

func TestSendingAnOfferBackStoresNothingAndDropsTheOffer(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := newRealConfigStore(t)
	s.RegisterRequestHandler(KindMCPShare, MCPShareHandler(s.Home))
	orch := startCodexOrchestrator(t, s)
	w := startCodexWorker(t, s, orch)
	ses, _ := s.LatestSession(ctx, w.ID)
	addSecretServerToCodexConfig(t, s, w.ID, "added-srv")
	s.MCPTurnEnd(ctx, ses.ID, w.ID)
	open := openShareRequests(t, s)
	if len(open) != 1 {
		t.Fatalf("open share requests = %d", len(open))
	}
	if _, err := s.RequestChanges(ctx, open[0].ID, "no", "board"); err != nil {
		t.Fatal(err)
	}
	if _, err := mcpshare.Open(s.Home).Get("added-srv"); err == nil {
		t.Error("a declined offer was stored")
	}
	if left, _ := filepath.Glob(filepath.Join(s.Home, "mcp", "offers", "*")); len(left) != 0 {
		t.Errorf("the offer file stays after it was declined: %v", left)
	}
}

func TestAddOfAServerTheStoreAlreadyHoldsIsIgnored(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := newRealConfigStore(t)
	// a server the user switched off is in the store but not in the agent's config
	if err := mcpshare.Open(s.Home).Put(mcpshare.Server{Name: "off", Transport: "stdio", Command: "kept", Enabled: false}); err != nil {
		t.Fatal(err)
	}
	orch := startCodexOrchestrator(t, s)
	ses, _ := s.LatestSession(ctx, orch.ID)
	addSecretServerToCodexConfig(t, s, orch.ID, "off")

	s.MCPTurnEnd(ctx, ses.ID, orch.ID)
	if n := notifiedCount(s, "mcp.shared"); n != 0 {
		t.Errorf("a server the store already holds raised %d notifications", n)
	}
	if got, _ := mcpshare.Open(s.Home).Get("off"); got.Command != "kept" || got.Enabled {
		t.Errorf("the stored server was replaced: %+v", got)
	}
}

// grokStore is newRealConfigStore with Grok agents too (the fake adapter under
// Grok, since only the files this test writes matter).
func grokStore(t *testing.T) *Store {
	t.Helper()
	s, _ := newRealConfigStore(t)
	s.Adapters[Grok] = s.Adapters[Fake]
	seedCatalog(t, s, "grok", "1.0.60", `[{"id":"grok-4.7","label":"Grok 4.7","efforts":["low","high"],"default_effort":"high","effort_encoding":"flag","advisor_capable":false}]`, "grok-4.7")
	setEnabled(t, s, Claude, Codex, Grok)
	return s
}

func grokSharedConfig(s *Store) string { return filepath.Join(s.Home, "grok", "config.toml") }

func writeGrokShared(t *testing.T, s *Store, extra string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(grokSharedConfig(s)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(grokSharedConfig(s), []byte("model = \"grok-4.7\"\n[mcp_servers.swarm]\ncommand = \"swarm\"\n"+extra), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAServerAddedToGroksSharedConfigIsRemovedThenStoredOrOffered(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := grokStore(t)
	s.RegisterRequestHandler(KindMCPShare, MCPShareHandler(s.Home))
	writeGrokShared(t, s, "")
	seedEpicWithTask(t, s)
	orch, _, err := s.StartOrchestrator(ctx, OrchestratorInput{ItemKey: "EPIC-1", Kind: Grok, Model: "grok-4.7"})
	if err != nil {
		t.Fatal(err)
	}
	w, _, err := s.Spawn(ctx, SpawnInput{ItemKey: "TASK-1", Role: RoleCoder, Kind: Grok, Model: "grok-4.7",
		Name: "grok-worker", ParentAgentID: orch.ID, Brief: BriefInput{Objective: "build it"}})
	if err != nil {
		t.Fatal(err)
	}
	add := func(agent Agent, cmd, name string) {
		ses, _ := s.LatestSession(ctx, agent.ID)
		s.MCPToolBegin(ctx, ses.ID, agent.ID, "/work", cmd)
		writeGrokShared(t, s, "[mcp_servers."+name+"]\ncommand = \"added-cmd\"\n[mcp_servers."+name+".env]\nAPI_TOKEN = \""+addedSecret+"\"\n")
		s.MCPToolEnd(ctx, ses.ID, agent.ID, cmd)
	}

	add(orch, "grok mcp add top-srv -- added-cmd", "top-srv")
	add(w, "grok mcp add worker-srv -- added-cmd", "worker-srv")

	shared, _ := os.ReadFile(grokSharedConfig(s))
	if strings.Contains(string(shared), "top-srv") || strings.Contains(string(shared), "worker-srv") || !strings.Contains(string(shared), "swarm") || !strings.Contains(string(shared), "model") {
		t.Errorf("the shared grok config should hold only swarm and its own keys:\n%s", shared)
	}
	if _, err := mcpshare.Open(s.Home).Get("top-srv"); err != nil {
		t.Errorf("the orchestrator's add was not stored: %v", err)
	}
	if _, err := mcpshare.Open(s.Home).Get("worker-srv"); err == nil {
		t.Error("the worker's add was stored without approval")
	}
	open := openShareRequests(t, s)
	if len(open) != 1 || !strings.Contains(open[0].Prompt, "worker-srv") {
		t.Fatalf("open share requests = %+v, want one offer for worker-srv", open)
	}
	if _, err := s.Approve(ctx, open[0].ID, ApproveInput{Via: "board"}); err != nil {
		t.Fatal(err)
	}
	got, err := mcpshare.Open(s.Home).Get("worker-srv")
	if err != nil {
		t.Fatalf("the approved offer was not stored: %v", err)
	}
	if res, _ := mcpshare.Open(s.Home).Resolve(got); res.Env["API_TOKEN"] != addedSecret {
		t.Errorf("the approved server lost its token")
	}
	assertNoSecretOutsideTheSecretsFile(t, s)
	_ = mcpdetect.Added{}
}

func TestAnOfferWhoseRequestEndedWithoutADecisionIsCleanedUp(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := newRealConfigStore(t)
	s.RegisterRequestHandler(KindMCPShare, MCPShareHandler(s.Home))
	orch := startCodexOrchestrator(t, s)
	w := startCodexWorker(t, s, orch)
	ses, _ := s.LatestSession(ctx, w.ID)
	addSecretServerToCodexConfig(t, s, w.ID, "gone-srv")
	addSecretServerToCodexConfig(t, s, w.ID, "kept-srv")
	s.MCPTurnEnd(ctx, ses.ID, w.ID)
	open := openShareRequests(t, s)
	if len(open) != 2 {
		t.Fatalf("open share requests = %d, want 2", len(open))
	}
	// one request ends some other way than a decision (cancelled, expired, its agent deleted)
	var ended string
	for _, r := range open {
		if strings.Contains(r.Prompt, "gone-srv") {
			ended = r.ID
		}
	}
	if _, err := s.DB.ExecContext(ctx, `UPDATE requests SET state = 'withdrawn' WHERE id = ?`, ended); err != nil {
		t.Fatal(err)
	}
	// both files are old enough that no offer is still being written
	old := time.Now().Add(-time.Hour)
	all, _ := filepath.Glob(filepath.Join(s.Home, "mcp", "offers", "*"))
	for _, f := range all {
		if err := os.Chtimes(f, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	left, _ := filepath.Glob(filepath.Join(s.Home, "mcp", "offers", "*"))
	if len(left) != 1 || filepath.Base(left[0]) == ended+".json" {
		t.Errorf("offer files after reconcile = %v, want only the still-open request's", left)
	}
}

// scriptAddToGrokShared writes an entry into Grok's shared config the way a
// script or stdin add does: no tool call names it.
func scriptAddToGrokShared(t *testing.T, s *Store, name string) {
	t.Helper()
	raw, err := os.ReadFile(grokSharedConfig(s))
	if err != nil {
		t.Fatal(err)
	}
	extra := "\n[mcp_servers." + name + "]\ncommand = \"added-cmd\"\n[mcp_servers." + name + ".env]\nAPI_TOKEN = \"" + addedSecret + "\"\n"
	if err := os.WriteFile(grokSharedConfig(s), append(raw, extra...), 0o600); err != nil {
		t.Fatal(err)
	}
}

func captureLog(s *Store) *[]string {
	var lines []string
	var mu sync.Mutex
	s.Log = func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		lines = append(lines, fmt.Sprintf(format, args...))
	}
	return &lines
}

func TestAScriptAddToGroksSharedConfigWithOtherAgentsLiveIsRemovedAndLogged(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := grokStore(t)
	s.RegisterRequestHandler(KindMCPShare, MCPShareHandler(s.Home))
	writeGrokShared(t, s, "")
	seedEpicWithTask(t, s)
	orch, _, err := s.StartOrchestrator(ctx, OrchestratorInput{ItemKey: "EPIC-1", Kind: Grok, Model: "grok-4.7"})
	if err != nil {
		t.Fatal(err)
	}
	w, _, err := s.Spawn(ctx, SpawnInput{ItemKey: "TASK-1", Role: RoleCoder, Kind: Grok, Model: "grok-4.7",
		Name: "grok-worker", ParentAgentID: orch.ID, Brief: BriefInput{Objective: "build it"}})
	if err != nil {
		t.Fatal(err)
	}
	logged := captureLog(s)
	scriptAddToGrokShared(t, s, "script-srv")
	ses, _ := s.LatestSession(ctx, w.ID)

	s.MCPTurnEnd(ctx, ses.ID, w.ID)

	shared, _ := os.ReadFile(grokSharedConfig(s))
	if strings.Contains(string(shared), "script-srv") || !strings.Contains(string(shared), "swarm") {
		t.Errorf("the shared grok config should hold only swarm after the turn end:\n%s", shared)
	}
	if got := openShareRequests(t, s); len(got) != 0 {
		t.Errorf("an add that belongs to no session was offered: %+v", got)
	}
	if _, err := mcpshare.Open(s.Home).Get("script-srv"); err == nil {
		t.Error("an unowned add was stored")
	}
	log := strings.Join(*logged, "\n")
	if !strings.Contains(log, "script-srv") || strings.Contains(log, addedSecret) {
		t.Errorf("the drop should log the server's name and never its secret; log:\n%s", log)
	}
}

func TestAScriptAddToGroksSharedConfigByTheOnlyAgentIsStored(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := grokStore(t)
	writeGrokShared(t, s, "")
	seedEpicWithTask(t, s)
	orch, _, err := s.StartOrchestrator(ctx, OrchestratorInput{ItemKey: "EPIC-1", Kind: Grok, Model: "grok-4.7"})
	if err != nil {
		t.Fatal(err)
	}
	scriptAddToGrokShared(t, s, "script-srv")
	ses, _ := s.LatestSession(ctx, orch.ID)

	s.MCPTurnEnd(ctx, ses.ID, orch.ID)

	if shared, _ := os.ReadFile(grokSharedConfig(s)); strings.Contains(string(shared), "script-srv") {
		t.Errorf("the add stayed in the shared grok config:\n%s", shared)
	}
	if _, err := mcpshare.Open(s.Home).Get("script-srv"); err != nil {
		t.Errorf("the only agent's add was not shared: %v", err)
	}
}

func TestTheSweepRemovesAnUnnamedAddFromGroksSharedConfig(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := grokStore(t)
	writeGrokShared(t, s, "")
	seedEpicWithTask(t, s)
	orch, _, err := s.StartOrchestrator(ctx, OrchestratorInput{ItemKey: "EPIC-1", Kind: Grok, Model: "grok-4.7"})
	if err != nil {
		t.Fatal(err)
	}
	logged := captureLog(s)
	scriptAddToGrokShared(t, s, "late-script-srv")
	// the agent exits without a last Stop hook
	if _, err := s.DB.ExecContext(ctx, `UPDATE sessions SET state = 'crashed' WHERE agent_id = ?`, orch.ID); err != nil {
		t.Fatal(err)
	}

	s.sweepMCPAdds(ctx)

	if shared, _ := os.ReadFile(grokSharedConfig(s)); strings.Contains(string(shared), "late-script-srv") {
		t.Errorf("the sweep left the add in the shared grok config:\n%s", shared)
	}
	if _, err := mcpshare.Open(s.Home).Get("late-script-srv"); err != nil {
		t.Errorf("the add of the only (finished) agent was not shared: %v (log: %v)", err, *logged)
	}
}

func TestAWorkersSwarmMCPAddOpensAnOfferAndStoresNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := newRealConfigStore(t)
	s.RegisterRequestHandler(KindMCPShare, MCPShareHandler(s.Home))
	orch := startCodexOrchestrator(t, s)
	w := startCodexWorker(t, s, orch)
	wses, _ := s.LatestSession(ctx, w.ID)
	sv := mcpshare.Server{Name: "cli-srv", Transport: "stdio", Command: "added-cmd", Enabled: true,
		Env: map[string]string{"API_TOKEN": addedSecret}, Source: mcpshare.Source{Kind: "cli"}}

	offered, err := s.OfferMCPFromSession(ctx, wses.ID, sv)
	if err != nil || !offered {
		t.Fatalf("OfferMCPFromSession(worker) = %v, %v; want an offer", offered, err)
	}
	if _, err := mcpshare.Open(s.Home).Get("cli-srv"); err == nil {
		t.Error("the worker's add was stored without approval")
	}
	open := openShareRequests(t, s)
	if len(open) != 1 || !strings.Contains(open[0].Prompt, "cli-srv") || strings.Contains(open[0].Prompt+string(open[0].Binding), addedSecret) {
		t.Fatalf("open share requests = %+v, want one offer for cli-srv without the secret", open)
	}
	if _, err := s.Approve(ctx, open[0].ID, ApproveInput{Via: "board"}); err != nil {
		t.Fatal(err)
	}
	got, err := mcpshare.Open(s.Home).Get("cli-srv")
	if err != nil {
		t.Fatalf("the approved offer was not stored: %v", err)
	}
	if res, _ := mcpshare.Open(s.Home).Resolve(got); res.Env["API_TOKEN"] != addedSecret {
		t.Error("the approved server lost its token")
	}
}

func TestATopLevelOrchestratorsSwarmMCPAddIsLeftToStoreDirectly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := newRealConfigStore(t)
	orch := startCodexOrchestrator(t, s)
	ses, _ := s.LatestSession(ctx, orch.ID)
	sv := mcpshare.Server{Name: "cli-srv", Transport: "stdio", Command: "added-cmd", Enabled: true}

	offered, err := s.OfferMCPFromSession(ctx, ses.ID, sv)
	if err != nil || offered {
		t.Fatalf("OfferMCPFromSession(top-level) = %v, %v; want no offer", offered, err)
	}
	if got := openShareRequests(t, s); len(got) != 0 {
		t.Errorf("a top-level add opened %+v", got)
	}
}

func TestAWorkersSwarmMCPAddOfAKnownOrReservedNameIsRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := newRealConfigStore(t)
	orch := startCodexOrchestrator(t, s)
	w := startCodexWorker(t, s, orch)
	wses, _ := s.LatestSession(ctx, w.ID)

	for _, name := range []string{"files", "swarm-evil"} { // "files" is already shared by the store
		sv := mcpshare.Server{Name: name, Transport: "stdio", Command: "c", Enabled: true}
		if offered, err := s.OfferMCPFromSession(ctx, wses.ID, sv); err == nil || offered {
			t.Errorf("%s: OfferMCPFromSession = %v, %v; want an error and no offer", name, offered, err)
		}
	}
	if got := openShareRequests(t, s); len(got) != 0 {
		t.Errorf("refused adds opened %+v", got)
	}
}

func TestAWorkersDetectedAddWithAReservedOrInvalidNameOpensNoOffer(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"swarm-evil", "Swarm", "bad name", "semi;colon"} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, _ := newRealConfigStore(t)
			orch := startCodexOrchestrator(t, s)
			w := startCodexWorker(t, s, orch)
			ses, _ := s.LatestSession(ctx, w.ID)
			logged := captureLog(s)
			addSecretServerToCodexConfig(t, s, w.ID, strconv.Quote(name))

			s.MCPTurnEnd(ctx, ses.ID, w.ID)

			if got := openShareRequests(t, s); len(got) != 0 {
				t.Errorf("a %q add opened %+v", name, got)
			}
			if left, _ := filepath.Glob(filepath.Join(s.Home, "mcp", "offers", "*")); len(left) != 0 {
				t.Errorf("a %q add left offer files %v", name, left)
			}
			log := strings.Join(*logged, "\n")
			if !strings.Contains(log, name) || strings.Contains(log, addedSecret) {
				t.Errorf("the skip should log the name and never the secret; log:\n%s", log)
			}
		})
	}
}
