package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/mcpshare"
)

func openMCPShareRequests(t *testing.T, e *runtimeEnv) int {
	t.Helper()
	var n int
	if err := e.s.DB.QueryRowContext(bg, `SELECT COUNT(*) FROM requests WHERE kind = 'mcp_share' AND state = 'open'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestMCPOfferRouteOffersAWorkersServerAndLeavesAnOrchestratorsToStore(t *testing.T) {
	e, seed := newRuntimeServer(t)
	worker := seedRunningAgent(t, e)
	var workerSession string
	if err := e.s.DB.QueryRowContext(bg, `SELECT ses.id FROM sessions ses JOIN agents a ON a.id = ses.agent_id WHERE a.name = ?`, worker).Scan(&workerSession); err != nil {
		t.Fatal(err)
	}
	body := json.RawMessage(`{"name":"w-srv","transport":"stdio","command":"npx","env":{"API_TOKEN":"HTTPSECRET"},"enabled":true}`)
	offer := func(session string) (int, []byte) {
		return e.call(http.MethodPost, "/api/mcp/offers", body, daemonToken, "X-Swarm-Session", session)
	}

	code, out := offer(workerSession)
	if code != 200 || !strings.Contains(string(out), `"offered":true`) {
		t.Fatalf("worker offer = %d %s; want offered", code, out)
	}
	if n := openMCPShareRequests(t, e); n != 1 {
		t.Errorf("open mcp_share requests = %d, want 1", n)
	}
	if _, err := mcpshare.Open(e.RT.Home).Get("w-srv"); err == nil {
		t.Error("the worker's server was stored without approval")
	}

	code, out = offer(seed.SessionID)
	if code != 200 || !strings.Contains(string(out), `"offered":false`) {
		t.Fatalf("top-level orchestrator offer = %d %s; want offered false", code, out)
	}
	if n := openMCPShareRequests(t, e); n != 1 {
		t.Errorf("a top-level add opened a request: %d open", n)
	}

	if code, out := e.call(http.MethodPost, "/api/mcp/offers", body, daemonToken); code != 400 {
		t.Errorf("an offer with no session = %d %s; want 400", code, out)
	}
	if code, out := offer("ses_nobody"); code < 400 {
		t.Errorf("an offer from an unknown session = %d %s; want an error", code, out)
	}
}
