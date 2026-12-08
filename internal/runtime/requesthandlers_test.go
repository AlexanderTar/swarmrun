package runtime

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

// handlerCalls records what a fake handler was asked to carry out.
type handlerCalls struct {
	calls []RequestDecision
	kinds []RequestKind
	items []string
	err   error
}

func (h *handlerCalls) handle(_ context.Context, _ *sql.Tx, req Request, d RequestDecision) error {
	if h.err != nil {
		return h.err
	}
	h.calls = append(h.calls, d)
	h.kinds = append(h.kinds, req.Kind)
	h.items = append(h.items, req.ItemID)
	return nil
}

// openItemless stores an open request of an item-less kind, owned by agentID when given
// (an MCP share offer comes from a worker; a Swarm update from the daemon, with no agent).
func openItemless(t *testing.T, s *Store, id string, kind RequestKind, agentID, sessionID, binding string) {
	t.Helper()
	var agent, ses, bind any
	if agentID != "" {
		agent, ses = agentID, sessionID
	}
	if binding != "" {
		bind = binding
	}
	if _, err := s.DB.ExecContext(context.Background(), `INSERT INTO requests
		(id, kind, is_hitl, agent_id, session_id, item_id, prompt, options_json, state, binding_json, created_at)
		VALUES (?, ?, 0, ?, ?, NULL, 'Share this server?', '[]', 'open', ?, 1)`,
		id, string(kind), agent, ses, bind); err != nil {
		t.Fatal(err)
	}
}

func TestBoardDecisionOnAnItemlessRequestReachesItsHandler(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, kind := range []RequestKind{KindSwarmUpdate, KindMCPShare} {
		t.Run(string(kind)+"/approve", func(t *testing.T) {
			s, _, _ := newStore(t)
			h := &handlerCalls{}
			s.RegisterRequestHandler(kind, h.handle)
			openItemless(t, s, "req_a", kind, "", "", "")

			got, err := s.Approve(ctx, "req_a", ApproveInput{Via: "board", Comment: "go ahead"})
			if err != nil {
				t.Fatal(err)
			}
			if got.State != "approved" {
				t.Fatalf("state = %s, want approved", got.State)
			}
			want := []RequestDecision{{State: "approved", Comment: "go ahead", Via: "board"}}
			if len(h.calls) != 1 || h.calls[0] != want[0] || h.kinds[0] != kind || h.items[0] != "" {
				t.Fatalf("handler calls = %+v kinds=%v items=%q, want %+v for %s with no item", h.calls, h.kinds, h.items, want, kind)
			}
			w, err := s.RequestWireByID(ctx, "req_a")
			if err != nil || w.Kind != kind || w.ItemKey != "" || w.State != "approved" {
				t.Fatalf("wire = %+v, %v; want a resolved %s with no item", w, err, kind)
			}
		})
		t.Run(string(kind)+"/request changes", func(t *testing.T) {
			s, _, _ := newStore(t)
			h := &handlerCalls{}
			s.RegisterRequestHandler(kind, h.handle)
			openItemless(t, s, "req_c", kind, "", "", "")

			got, err := s.RequestChanges(ctx, "req_c", "only the read-only tools", "board")
			if err != nil {
				t.Fatal(err)
			}
			if got.State != "changes_requested" {
				t.Fatalf("state = %s, want changes_requested", got.State)
			}
			if len(h.calls) != 1 || h.calls[0] != (RequestDecision{State: "changes_requested", Comment: "only the read-only tools", Via: "board"}) {
				t.Fatalf("handler calls = %+v", h.calls)
			}
		})
	}
}

func TestItemlessRequestWithoutAHandlerIsRefusedAndStaysOpen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _, _ := newStore(t)
	h := &handlerCalls{}
	s.RegisterRequestHandler(KindMCPShare, h.handle) // the other kind's handler must not cover this one
	openItemless(t, s, "req_u", KindSwarmUpdate, "", "", "")

	if _, err := s.Approve(ctx, "req_u", ApproveInput{Via: "board"}); err == nil {
		t.Fatal("approving a kind with no registered handler succeeded")
	}
	if _, err := s.RequestChanges(ctx, "req_u", "no", "board"); err == nil {
		t.Fatal("requesting changes on a kind with no registered handler succeeded")
	}
	got, err := s.RequestByID(ctx, "req_u")
	if err != nil || got.State != "open" {
		t.Fatalf("request = %s, %v; want it still open", got.State, err)
	}
	if len(h.calls) != 0 {
		t.Fatalf("a handler for another kind was called: %+v", h.calls)
	}
}

func TestFailingHandlerLeavesTheRequestOpen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _, _ := newStore(t)
	h := &handlerCalls{err: errors.New("cannot start the update")}
	s.RegisterRequestHandler(KindSwarmUpdate, h.handle)
	openItemless(t, s, "req_f", KindSwarmUpdate, "", "", "")

	if _, err := s.Approve(ctx, "req_f", ApproveInput{Via: "board"}); err == nil {
		t.Fatal("approve succeeded although its handler failed")
	}
	got, _ := s.RequestByID(ctx, "req_f")
	if got.State != "open" {
		t.Fatalf("state = %s, want open so the user can decide again", got.State)
	}
	h.err = nil
	if _, err := s.Approve(ctx, "req_f", ApproveInput{Via: "board"}); err != nil {
		t.Fatalf("second approve: %v", err)
	}
	if len(h.calls) != 1 {
		t.Fatalf("handler calls = %d, want 1", len(h.calls))
	}
}

// answeredNative stores the terminal answer a hooked agent's native question got for ref.
func answeredNative(t *testing.T, s *Store, agentID, sessionID, itemID, ref, answer string) {
	t.Helper()
	if _, err := s.DB.ExecContext(context.Background(), `INSERT INTO requests
		(id, kind, is_hitl, agent_id, session_id, item_id, prompt, options_json, state, binding_json,
		 response_text, responded_via, responded_at, created_at)
		VALUES ('req_q_'||?, 'question', 1, ?, ?, ?, 'Share this server?', '["Approve","Request changes"]',
		 'answered', json_object('ref', ?), ?, 'terminal', 2, 2)`,
		ref, agentID, sessionID, itemID, ref, answer); err != nil {
		t.Fatal(err)
	}
}

func TestNativeAnswerOnAnItemlessRequestReachesItsHandler(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	frozen := `{"header":"MCP share","question":"Share this server?"}`
	for _, tc := range []struct {
		name, decision, answer string
		state                  RequestState
	}{
		{"approve", "approve", "Approve", "approved"},
		{"request changes", "request_changes", "Request changes: read-only tools only", "changes_requested"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, _ := newStore(t)
			h := &handlerCalls{}
			s.RegisterRequestHandler(KindMCPShare, h.handle)
			_, a, _, err := s.StartSpike(ctx, SpikeInput{Name: "Native itemless", Intent: "feature", Kind: Fake, Model: "fake-1"})
			if err != nil {
				t.Fatal(err)
			}
			ses := mustSessionID(t, s, a.ID)
			openItemless(t, s, "req_n", KindMCPShare, a.ID, ses, frozen)
			answeredNative(t, s, a.ID, ses, a.ItemID, "req_n", tc.answer)

			got, err := s.Ask(ctx, ses, AskInput{Kind: "native_answer", Ref: "req_n", Decision: tc.decision})
			if err != nil {
				t.Fatal(err)
			}
			if got.State != tc.state {
				t.Fatalf("state = %s, want %s", got.State, tc.state)
			}
			if len(h.calls) != 1 || h.calls[0].State != tc.state || h.calls[0].Via != "terminal" || h.items[0] != "" {
				t.Fatalf("handler calls = %+v items=%q, want one %s decision via terminal", h.calls, h.items, tc.state)
			}
		})
	}
}

func TestNativeAnswerOnAnItemlessRequestWithoutAHandlerIsRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _, _ := newStore(t)
	_, a, _, err := s.StartSpike(ctx, SpikeInput{Name: "Native unhandled", Intent: "feature", Kind: Fake, Model: "fake-1"})
	if err != nil {
		t.Fatal(err)
	}
	ses := mustSessionID(t, s, a.ID)
	openItemless(t, s, "req_n", KindMCPShare, a.ID, ses, `{"header":"MCP share","question":"Share this server?"}`)
	answeredNative(t, s, a.ID, ses, a.ItemID, "req_n", "Approve")

	if _, err := s.Ask(ctx, ses, AskInput{Kind: "native_answer", Ref: "req_n", Decision: "approve"}); err == nil {
		t.Fatal("native approve of a kind with no registered handler succeeded")
	}
	if got, _ := s.RequestByID(ctx, "req_n"); got.State != "open" {
		t.Fatalf("state = %s, want open", got.State)
	}
}
