package runtime

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/items"
)

// deferredFinishSetup opens a finish request on a chore, shows the user its question and records a free-text
// answer ("stop asking, I'll decide on the board") that is neither an approval nor a change request. It returns
// the orchestrator's session, the request and every relay the agent has already acked.
func deferredFinishSetup(t *testing.T) (*Store, string, Request) {
	t.Helper()
	s, ses, req := acceptWithOptions(t)
	p, _ := relayFor(t, s, req.AgentID, req.ID)
	np := decodeNP(t, p)
	hookSimulate(t, s, ses, np, "Stop asking me, I'll decide on the board")
	mustExec(t, s.DB, `UPDATE messages SET state = 'acked' WHERE request_id = ?`, req.ID)
	return s, ses, req
}

func requestRelays(t *testing.T, s *Store, agentID, reqID string) (events []string, withBlock int) {
	t.Helper()
	rows, err := s.DB.Query(`SELECT json_extract(payload_json, '$.event'),
		json_extract(payload_json, '$.chat_block') IS NOT NULL FROM messages
		WHERE to_agent_id = ? AND kind = 'relay' AND request_id = ? ORDER BY seq`, agentID, reqID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var ev string
		var block bool
		if err := rows.Scan(&ev, &block); err != nil {
			t.Fatal(err)
		}
		events = append(events, ev)
		if block {
			withBlock++
		}
	}
	return events, withBlock
}

// BUG-224: a user who answers the finish dialog with free text and asks not to be prompted again can defer the
// request. It stays open, and a quota-reset wake in the same session no longer re-asks it.
func TestDeferredFinishRequestStaysOpenAndQuietOnWake(t *testing.T) {
	t.Parallel()
	s, ses, req := deferredFinishSetup(t)
	ctx := context.Background()
	a, err := s.AgentByID(ctx, req.AgentID)
	if err != nil {
		t.Fatal(err)
	}
	before, _ := requestRelays(t, s, req.AgentID, req.ID)

	if _, err := s.Ask(ctx, ses, AskInput{Kind: "native_answer", Ref: req.ID, Decision: "defer"}); err != nil {
		t.Fatalf("defer after a free-text answer: %v", err)
	}
	if got, _ := s.RequestByID(ctx, req.ID); got.State != "open" {
		t.Fatalf("deferred request state = %q, want open", got.State)
	}
	n, err := s.resurfaceOpenRequests(ctx, a, ses, false, time.Time{})
	if err != nil || n != 0 {
		t.Fatalf("wake: n = %d (err %v), want no request for the agent to ask", n, err)
	}
	if after, _ := requestRelays(t, s, req.AgentID, req.ID); len(after) != len(before) {
		t.Fatalf("a wake relayed a deferred request: %v then %v", before, after)
	}
}

// Without a deferral the same wake asks again; this keeps the test above honest.
func TestUndeferredFinishRequestIsReaskedOnWake(t *testing.T) {
	t.Parallel()
	s, ses, req := deferredFinishSetup(t)
	ctx := context.Background()
	a, _ := s.AgentByID(ctx, req.AgentID)
	before, _ := requestRelays(t, s, req.AgentID, req.ID)
	if _, err := s.resurfaceOpenRequests(ctx, a, ses, false, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if after, _ := requestRelays(t, s, req.AgentID, req.ID); len(after) != len(before)+1 {
		t.Fatalf("relays %v then %v, want one more", before, after)
	}
}

// A fresh session still hears about a deferred request, once, as a reminder to print: no question follows.
func TestFreshSessionGetsDeferredFinishRequestAsPrintOnlyReminder(t *testing.T) {
	t.Parallel()
	s, ses, req := deferredFinishSetup(t)
	ctx := context.Background()
	a, _ := s.AgentByID(ctx, req.AgentID)
	if _, err := s.Ask(ctx, ses, AskInput{Kind: "native_answer", Ref: req.ID, Decision: "defer"}); err != nil {
		t.Fatal(err)
	}
	before, _ := requestRelays(t, s, req.AgentID, req.ID)
	if _, err := s.resurfaceOpenRequests(ctx, a, ses, true, time.Time{}); err != nil {
		t.Fatal(err)
	}
	passPrint(t, s, ses) // the agent printed it and its turn ended
	after, withBlock := requestRelays(t, s, req.AgentID, req.ID)
	added := after[len(before):]
	if len(added) != 1 || added[0] != "request_open" {
		t.Fatalf("relays added for a fresh session = %v, want one request_open and no request_ask", added)
	}
	if withBlock == 0 {
		t.Fatal("the reminder carries no chat_block to print")
	}
	if got, _ := s.RequestByID(ctx, req.ID); got.State != "open" {
		t.Fatalf("state = %q, want open", got.State)
	}
}

// Deferral belongs to one integration: a new integrated opens a fresh request that is asked as usual.
func TestNewIntegratedClearsFinishDeferral(t *testing.T) {
	t.Parallel()
	s, ses, req := deferredFinishSetup(t)
	ctx := context.Background()
	if _, err := s.Ask(ctx, ses, AskInput{Kind: "native_answer", Ref: req.ID, Decision: "defer"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WriteCheckpoint(ctx, ses, CheckpointInput{Kind: Integrated, Summary: "merged again",
		Git:          []GitRef{{Repo: "proj", Branch: "swarm/chore-1", SHA: "9a8b7c60000"}},
		Verification: []Verify{{Cmd: "go test ./...", Phase: "green", OK: true}}}); err != nil {
		t.Fatal(err)
	}
	var fresh string
	mustQueryRow(t, s, &fresh, `SELECT id FROM requests WHERE item_id = (SELECT item_id FROM requests WHERE id = ?)
		AND kind = 'accept_fix' AND state = 'open'`, req.ID)
	if fresh == req.ID {
		t.Fatal("the deferred request survived a new integrated")
	}
	a, _ := s.AgentByID(ctx, req.AgentID)
	if _, err := s.resurfaceOpenRequests(ctx, a, ses, false, time.Time{}); err != nil {
		t.Fatal(err)
	}
	events, _ := requestRelays(t, s, req.AgentID, fresh)
	if len(events) == 0 || events[0] != "request_open" {
		t.Fatalf("relays for the new request = %v, want it asked as usual", events)
	}
	passPrint(t, s, ses)
	events, _ = requestRelays(t, s, req.AgentID, fresh)
	if !strings.Contains(strings.Join(events, ","), "request_ask") {
		t.Fatalf("relays for the new request = %v, want a request_ask after the print", events)
	}
}

// A deferral is the user's own words, not the agent's: with no answered question for the request there is
// nothing to defer.
func TestDeferNeedsTheUsersAnswer(t *testing.T) {
	t.Parallel()
	s, ses, req := acceptWithOptions(t)
	ctx := context.Background()
	if _, err := s.Ask(ctx, ses, AskInput{Kind: "native_answer", Ref: req.ID, Decision: "defer"}); err == nil ||
		!strings.Contains(err.Error(), "No answered native prompt") {
		t.Fatalf("defer with no answer: err = %v, want a refusal asking for the user's answer", err)
	}
	if deferred := bindingValue(t, s, req.ID, "$.deferred_at"); deferred != "" {
		t.Fatalf("a refused defer marked the request deferred at %s", deferred)
	}
}

// Deferring only silences the agent: the user can still decide on the board afterwards.
func TestDeferredFinishRequestCanStillBeApprovedOnTheBoard(t *testing.T) {
	t.Parallel()
	s, ses, req := deferredFinishSetup(t)
	ctx := context.Background()
	if _, err := s.Ask(ctx, ses, AskInput{Kind: "native_answer", Ref: req.ID, Decision: "defer"}); err != nil {
		t.Fatal(err)
	}
	cur, err := s.RequestByID(ctx, req.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Approve(ctx, req.ID, ApproveInput{Binding: cur.Binding, Merge: "custom", Choice: "Keep branch", Via: "board"}); err != nil {
		t.Fatalf("board approval of a deferred request: %v", err)
	}
	if got, _ := s.RequestByID(ctx, req.ID); got.State != "approved" {
		t.Fatalf("state = %q, want approved", got.State)
	}
}

// Deferring says the user decided nothing. When the dialog's answer is one of its option labels the user did
// decide, so a forwarded defer is refused and the request is not marked deferred.
func TestDeferRefusedWhenUserPickedAnOption(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, ses, req := acceptWithOptions(t)
	p, _ := relayFor(t, s, req.AgentID, req.ID)
	np := decodeNP(t, p)
	if len(np.Options) < 2 {
		t.Fatalf("setup: prompt has %d options", len(np.Options))
	}
	picked := np.Options[0]
	hookSimulate(t, s, ses, np, picked)

	_, err := s.Ask(ctx, ses, AskInput{Kind: "native_answer", Ref: req.ID, Decision: "defer"})
	var ie *items.Error
	if !errors.As(err, &ie) || ie.Code != items.CodeBadRequest {
		t.Fatalf("defer after the user picked %q: err = %v, want a bad-request refusal", picked, err)
	}
	var deferred bool
	mustQueryRow(t, s, &deferred, `SELECT json_extract(binding_json, '$.deferred_at') IS NOT NULL FROM requests WHERE id = ?`, req.ID)
	if deferred {
		t.Fatal("a refused defer marked the request deferred")
	}
}

// A quota-reset wake must not tell an agent to re-ask a finish question the user deferred. An undeferred open
// request still wakes the idle orchestrator with the reminder; a deferred one does not wake it at all.
func TestQuotaWakeDoesNotReaskDeferredFinishRequest(t *testing.T) {
	t.Parallel()
	for name, deferIt := range map[string]bool{"undeferred is reminded": false, "deferred stays quiet": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, tm, _ := newStore(t)
			ctx := context.Background()
			ses, req := openAcceptWithOptions(t, s)
			p, _ := relayFor(t, s, req.AgentID, req.ID)
			hookSimulate(t, s, ses, decodeNP(t, p), "Stop asking me, I'll decide on the board")
			mustExec(t, s.DB, `UPDATE messages SET state = 'acked' WHERE request_id = ?`, req.ID)
			if deferIt {
				if _, err := s.Ask(ctx, ses, AskInput{Kind: "native_answer", Ref: req.ID, Decision: "defer"}); err != nil {
					t.Fatal(err)
				}
			}
			a, err := s.AgentByID(ctx, req.AgentID)
			if err != nil {
				t.Fatal(err)
			}
			panes(tm, Pane{Session: a.Name, Command: "swarm-fake-agent"})
			tm.captures[a.Name] = []string{"─────\n❯ \n─────\n"} // idle
			mustExec(t, s.DB, `UPDATE sessions SET waiting = 1 WHERE id = ?`, ses)

			if _, err := s.WakeOnQuotaReset(ctx, Fake, tm.clk.Now().Add(-2*time.Minute)); err != nil {
				t.Fatal(err)
			}
			reminded := strings.Contains(strings.Join(tm.pasted, "\n"), "still wait on your user")
			if reminded == deferIt {
				t.Fatalf("deferred = %v, wake pasted %q: reminded = %v", deferIt, tm.pasted, reminded)
			}
		})
	}
}
