package httpapi

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/runtime"
)

func requestState(t *testing.T, e *runtimeEnv, id string) string {
	t.Helper()
	var st string
	if err := e.s.DB.QueryRowContext(bg, `SELECT state FROM requests WHERE id = ?`, id).Scan(&st); err != nil {
		t.Fatal(err)
	}
	return st
}

func assistantRequestEnv(t *testing.T) (*runtimeEnv, requestSeed) {
	t.Helper()
	withOwnIPs(t, "192.168.1.20")
	return newRequestServerWith(t, behindTheTunnel)
}

func TestRequestsToolListsOpenRequestsWithinRead(t *testing.T) {
	e, seed := assistantRequestEnv(t)
	_, tok := grantWith(t, e.env, "read")
	out := callTool(t, e.env, tok, "swarm_requests", map[string]any{"op": "list"})
	if out.IsError {
		t.Fatalf("list = %+v", out)
	}
	for _, id := range []string{seed.QuestionID, seed.ApprovalID} {
		if !strings.Contains(out.Text, id) {
			t.Errorf("open requests lack %s: %.400s", id, out.Text)
		}
	}
	if out := callTool(t, e.env, tok, "swarm_requests", map[string]any{"op": "frobnicate"}); !out.IsError {
		t.Errorf("unknown op = %+v, want an error", out)
	}
}

// Each request op is priced by its own scope, and a grant without it changes nothing.
func TestRequestsToolOpsAreRefusedWithoutTheirOwnScope(t *testing.T) {
	e, seed := assistantRequestEnv(t)
	_, writeOnly := grantWith(t, e.env, "read", "write")
	_, controlOnly := grantWith(t, e.env, "read", "write", "control")
	cases := []struct {
		name  string
		token string
		args  map[string]any
		scope string
		id    string
	}{
		{"answer a question needs control", writeOnly, map[string]any{"op": "answer", "id": seed.QuestionID, "text": "yes"}, "control", seed.QuestionID},
		{"answer an approval needs approve", controlOnly, map[string]any{"op": "answer", "id": seed.ApprovalID, "text": "yes"}, "approve", seed.ApprovalID},
		{"approve needs approve", controlOnly, map[string]any{"op": "approve", "id": seed.ApprovalID, "comment": "The user said: go ahead.", "section_sha256": seed.SectionHash}, "approve", seed.ApprovalID},
		{"request changes needs approve", controlOnly, map[string]any{"op": "request_changes", "id": seed.ApprovalID, "comment": "The user said: no."}, "approve", seed.ApprovalID},
		{"close spike needs approve", controlOnly, map[string]any{"op": "close_spike", "id": seed.ApprovalID}, "approve", seed.ApprovalID},
		{"confirm repos needs control", writeOnly, map[string]any{"op": "confirm_repos", "id": seed.ApprovalID, "repos": []string{}, "comment": "The user said: those repos."}, "control", seed.ApprovalID},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out := callTool(t, e.env, c.token, "swarm_requests", c.args)
			if !out.IsError || !strings.Contains(out.Text, c.scope) {
				t.Errorf("= %+v, want an error naming %s", out, c.scope)
			}
			if got := requestState(t, e, c.id); got != "open" {
				t.Errorf("request is %s after a refused call, want open", got)
			}
		})
	}
}

func TestRequestsToolAnswersApprovesAndSendsBackWithTheRightScopes(t *testing.T) {
	e, seed := assistantRequestEnv(t)
	_, controlOnly := grantWith(t, e.env, "read", "write", "control")
	_, approver := grantWith(t, e.env, "read", "write", "control", "approve")

	if out := callTool(t, e.env, controlOnly, "swarm_requests", map[string]any{"op": "answer", "id": seed.QuestionID, "text": "Yes, keep it."}); out.IsError {
		t.Fatalf("answer question = %+v", out)
	}
	if got := requestState(t, e, seed.QuestionID); got != "answered" {
		t.Errorf("question is %s, want answered", got)
	}
	// an approval needs the user's own words: no comment, no approval
	if out := callTool(t, e.env, approver, "swarm_requests", map[string]any{"op": "approve", "id": seed.ApprovalID, "section_sha256": seed.SectionHash}); !out.IsError {
		t.Errorf("approve with no comment = %+v, want an error", out)
	}
	if got := requestState(t, e, seed.ApprovalID); got != "open" {
		t.Fatalf("approval is %s after an uncommented approve, want open", got)
	}
	if out := callTool(t, e.env, approver, "swarm_requests", map[string]any{"op": "approve", "id": seed.ApprovalID,
		"section_sha256": seed.SectionHash, "comment": "The user wrote: looks right, go ahead."}); out.IsError {
		t.Fatalf("approve = %+v", out)
	}
	var via string
	e.s.DB.QueryRowContext(bg, `SELECT responded_via FROM requests WHERE id = ?`, seed.ApprovalID).Scan(&via)
	if got := requestState(t, e, seed.ApprovalID); got != "approved" || via != "assistant" {
		t.Errorf("approval = %s via %q, want approved via assistant", got, via)
	}
	if out := callTool(t, e.env, approver, "swarm_requests", map[string]any{"op": "request_changes", "id": seed.SecondApprovalID, "comment": "The user wrote: reword the intro."}); out.IsError {
		t.Fatalf("request changes = %+v", out)
	}
	if got := requestState(t, e, seed.SecondApprovalID); got != "changes_requested" {
		t.Errorf("second approval is %s, want changes_requested", got)
	}
}

func TestArtifactToolReadsARevisionAndRefusesAMissingOne(t *testing.T) {
	e, seed := assistantRequestEnv(t)
	_, tok := grantWith(t, e.env, "read")
	var artID string
	e.s.DB.QueryRowContext(bg, `SELECT artifact_id FROM requests WHERE id = ?`, seed.ApprovalID).Scan(&artID)
	out := callTool(t, e.env, tok, "swarm_artifact_get", map[string]any{"id": artID})
	if out.IsError || !strings.Contains(out.Text, "The flow is three screens.") {
		t.Errorf("artifact = %+v, want its markdown", out)
	}
	if out := callTool(t, e.env, tok, "swarm_artifact_get", map[string]any{"id": "art_nope"}); !out.IsError {
		t.Errorf("missing artifact = %+v, want an error", out)
	}
}

func TestAgentsToolListsAndControlsWithinScope(t *testing.T) {
	withOwnIPs(t, "192.168.1.20")
	e, _ := newRuntimeServerWith(t, behindTheTunnel)
	_, reader := grantWith(t, e.env, "read")
	_, controller := grantWith(t, e.env, "read", "write", "control")
	_, admin := grantWith(t, e.env, "read", "admin")

	out := callTool(t, e.env, reader, "swarm_agents", map[string]any{"op": "list"})
	if out.IsError || !strings.Contains(out.Text, "root-orchestrator") || !strings.Contains(out.Text, "task-worker") {
		t.Fatalf("list = %+v, want both seeded agents", out)
	}
	for _, op := range []string{"pause", "resume", "cancel", "retry", "handoff", "ack"} {
		out := callTool(t, e.env, reader, "swarm_agents", map[string]any{"op": op, "name": "task-worker"})
		if !out.IsError || !strings.Contains(out.Text, "control") {
			t.Errorf("%s with read only = %+v, want an error naming control", op, out)
		}
	}
	if out := callTool(t, e.env, controller, "swarm_agents", map[string]any{"op": "pane", "name": "task-worker"}); !out.IsError || !strings.Contains(out.Text, "admin") {
		t.Errorf("pane without admin = %+v, want an error naming admin (a pane can hold secrets)", out)
	}
	if out := callTool(t, e.env, admin, "swarm_agents", map[string]any{"op": "pane", "name": "task-worker"}); out.IsError {
		t.Errorf("pane with admin = %+v", out)
	}
	e.s.DB.ExecContext(bg, `UPDATE sessions SET state = 'running'`)
	if out := callTool(t, e.env, controller, "swarm_agents", map[string]any{"op": "pause", "name": "task-worker"}); out.IsError {
		t.Fatalf("pause = %+v", out)
	}
	var state string
	e.s.DB.QueryRowContext(bg, `SELECT s.state FROM sessions s JOIN agents a ON a.id = s.agent_id WHERE a.name = 'task-worker' ORDER BY s.started_at DESC LIMIT 1`).Scan(&state)
	if state == "running" {
		t.Errorf("the worker's session is still running after pause")
	}
	if out := callTool(t, e.env, controller, "swarm_agents", map[string]any{"op": "pause"}); !out.IsError {
		t.Errorf("pause with no name = %+v, want an error", out)
	}
}

func TestNotificationsToolListsAndMarksRead(t *testing.T) {
	withOwnIPs(t, "192.168.1.20")
	e, seed := newRuntimeServerWith(t, behindTheTunnel)
	_, reader := grantWith(t, e.env, "read")
	_, writer := grantWith(t, e.env, "read", "write")
	for i := range 2 {
		if err := e.s.Notify.Raise(bg, nil, runtime.NotifyInput{Kind: "agent.accepted", AgentName: seed.AgentName, ItemKey: seed.RootKey,
			Args: map[string]string{"name": fmt.Sprintf("a%d", i), "KEY": seed.RootKey, "title": "Root epic"}}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	unread := func() int {
		n, err := e.s.Notify.Unread(bg)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := unread()
	if before == 0 {
		t.Fatal("seeding raised no notification")
	}
	out := callTool(t, e.env, reader, "swarm_notifications", map[string]any{"op": "list"})
	if out.IsError || !strings.Contains(out.Text, seed.RootKey) {
		t.Fatalf("list = %+v", out)
	}
	if out := callTool(t, e.env, reader, "swarm_notifications", map[string]any{"op": "read_all"}); !out.IsError || !strings.Contains(out.Text, "write") {
		t.Errorf("read_all with read only = %+v, want an error naming write", out)
	}
	if unread() != before {
		t.Errorf("a refused read_all changed the unread count")
	}
	if out := callTool(t, e.env, writer, "swarm_notifications", map[string]any{"op": "read_all"}); out.IsError {
		t.Fatalf("read_all = %+v", out)
	}
	if unread() != 0 {
		t.Errorf("unread = %d after read_all, want 0", unread())
	}
}
