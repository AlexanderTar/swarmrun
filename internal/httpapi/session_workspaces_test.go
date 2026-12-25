package httpapi

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/runtime"
)

// BUG-227: doctor and install read every Claude session's work dir, so the
// list holds one small row per agent, built without any per-agent lookup: the
// finished agents below point at an item that doesn't exist, which fails the
// whole request as soon as something builds their node.
func TestSessionWorkspacesListsLatestSessionsWithoutPerAgentWork(t *testing.T) {
	s, seed := newRuntimeServer(t)
	conn, err := s.s.DB.Conn(bg)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(bg, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`PRAGMA foreign_keys = OFF`)
	exec(`DELETE FROM sessions`)
	exec(`UPDATE agents SET state = 'finished', kind = 'codex' WHERE name = ?`, seed.AgentName)
	agent := func(name, kind string, state runtime.AgentState) {
		t.Helper()
		exec(`INSERT INTO agents (id, name, kind, model, role, item_id, root_item_id, brief, state, created_at)
			VALUES (?, ?, ?, 'm', 'coder', 'itm_gone', 'itm_gone', 'b', ?, 1)`, "agt_"+name, name, kind, string(state))
	}
	session := func(name string, generation int, state, cwd string) {
		t.Helper()
		id := "ses_" + name + string(rune('0'+generation))
		exec(`INSERT INTO sessions (id, agent_id, attempt, generation, token_hash, tmux_name, cwd, state, cwd_kind, started_at)
			VALUES (?, ?, 1, ?, ?, ?, ?, ?, 'neutral', 1)`, id, "agt_"+name, generation, id, name, cwd, state)
	}
	agent("done-claude", "claude", runtime.AgentFinished)
	session("done-claude", 1, "crashed", "/h/work/old")
	session("done-claude", 2, "completed", "/h/work/2")
	agent("acked-claude", "claude", runtime.AgentAcknowledged)
	session("acked-claude", 1, "completed", "/h/work/3")
	agent("done-codex", "codex", runtime.AgentFinished) // of no use to the caller
	session("done-codex", 1, "completed", "/h/work/4")
	agent("live-codex", "codex", runtime.AgentActive) // its cwd is still in use
	session("live-codex", 1, "running", "/h/work/5")
	agent("live-claude", "claude", runtime.AgentActive)
	session("live-claude", 1, "crashed", "/h/work/6")
	session("live-claude", 2, "running", "/h/work/7")
	agent("queued-claude", "claude", runtime.AgentQueued) // no session yet

	rec := s.get(t, "/api/sessions/workspaces")
	if rec.Code != 200 {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	var got []map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	var rows []string
	for _, r := range got {
		if len(r) != 5 {
			t.Errorf("row = %v, want only agent, kind, agent_state, session_state and cwd", r)
		}
		rows = append(rows, r["agent"]+" "+r["kind"]+" "+r["agent_state"]+" "+r["session_state"]+" "+r["cwd"])
	}
	slices.Sort(rows)
	want := []string{
		"acked-claude claude acknowledged completed /h/work/3",
		"done-claude claude finished completed /h/work/2",
		"live-claude claude active running /h/work/7",
		"live-codex codex active running /h/work/5",
	}
	if !slices.Equal(rows, want) {
		t.Fatalf("rows = %q, want %q", rows, want)
	}
}

func TestSessionWorkspacesIsAnEmptyListWithoutAgents(t *testing.T) {
	s := newEmptyServer(t)
	if got := s.get(t, "/api/sessions/workspaces").Body.String(); got != "[]\n" && got != "[]" {
		t.Fatalf("body = %q, want []", got)
	}
}
