package runtime

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/db"
)

// runWorkflowToSuccess drives a gated build -> review workflow to workflow_succeeded
// while the orchestrator's session is set by prepare (called before the finish).
func runWorkflowToSuccess(t *testing.T, s *Store, prepare func(orch Agent)) Agent {
	t.Helper()
	ctx := context.Background()
	orch, taskKey := seedWorkflowTask(t, s, gatedBuildReviewSpec(t, 3))
	wtID, _, _, head := seedOwnedRepoWorktree(t, s, orch)
	st, err := s.StartWorkflow(ctx, orch, StartWorkflowInput{ItemKey: taskKey,
		Worktrees: []WorkflowWorktree{{WorktreeID: wtID, Mode: "rw"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.WriteCheckpoint(ctx, agentSessionForStep(t, s, st.ID, "build").ID, CheckpointInput{Kind: CompletedCkp, Summary: "done",
		Git: []GitRef{{Repo: "proj", Branch: "main", SHA: head, Dirty: false}}}); err != nil {
		t.Fatal(err)
	}
	prepare(orch)
	if _, err := s.WriteCheckpoint(ctx, agentSessionForStep(t, s, st.ID, "review").ID, CheckpointInput{Kind: CompletedCkp,
		Summary: "lgtm", Verdict: "pass"}); err != nil {
		t.Fatal(err)
	}
	return orch
}

// BUG-198: Claude reading as exhausted held every relay to a parent kind-wide, so
// a parent that was working got its workflow outcome hours late and as a
// truncated digest line. Only a recipient that is idle (no hook in
// the last three minutes, whatever its turn flag says: a turn cut off by a usage limit stays open) has its relays held.
func TestWorkflowSucceededRelayHeldOnlyForAnIdleParent(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		turnOpen  bool
		seenAgo   time.Duration // -1: never seen
		wantRelay bool
	}{
		{"working parent with an open turn", true, 5 * time.Second, true},
		{"parent whose last hook was seconds ago", false, 5 * time.Second, true},
		{"open turn cut off by a usage limit, last seen long ago", true, 10 * time.Minute, false},
		{"idle parent last seen long ago", false, 10 * time.Minute, false},
		{"parent never seen", false, -1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, _, _ := newStore(t)
			ctx := context.Background()
			orch := runWorkflowToSuccess(t, s, func(orch Agent) {
				s.Usage = fakeUsage{Fake: true} // out of usage once the reviewers are running
				ses, err := s.LatestSession(ctx, orch.ID)
				if err != nil {
					t.Fatal(err)
				}
				var seen any
				if tc.seenAgo >= 0 {
					seen = db.Millis(s.Now().Add(-tc.seenAgo))
				}
				if _, err := s.DB.ExecContext(ctx, `UPDATE sessions SET turn_open = ?, last_seen_at = ? WHERE id = ?`,
					boolToInt(tc.turnOpen), seen, ses.ID); err != nil {
					t.Fatal(err)
				}
			})
			delivered := countEvent(relayEvents(t, s, orch.ID), "workflow_succeeded")
			var held int
			if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM suppressed_relays WHERE agent_id = ? AND event = 'workflow_succeeded'`,
				orch.ID).Scan(&held); err != nil {
				t.Fatal(err)
			}
			if tc.wantRelay && (delivered != 1 || held != 0) {
				t.Fatalf("workflow_succeeded relays = %d, held rows = %d; want it queued at once and nothing held", delivered, held)
			}
			if !tc.wantRelay && (delivered != 0 || held != 1) {
				t.Fatalf("workflow_succeeded relays = %d, held rows = %d; want it held for the idle parent", delivered, held)
			}
		})
	}
}

// BUG-198: held outcome relays used to come back as one digest line cut to 120
// characters, which never looked like the relay the orchestrator was waiting
// for. When the hold lifts, workflow_succeeded, workflow_escalated, blocked and
// failed arrive as their own relay messages with the payload intact; every
// other held event keeps the digest.
func TestHeldOutcomeRelaysArriveWholeWhenTheHoldLifts(t *testing.T) {
	t.Parallel()
	s, _, fa := newStore(t)
	fa.WakeOK = true
	ctx := context.Background()
	_, a, _, _ := s.StartSpike(ctx, SpikeInput{Name: "Flushed", Intent: "feature", Kind: Fake, Model: "fake-1"})
	pad := strings.Repeat("evidence ", 80) // well past the 500-character hold sample
	payloads := map[string][]string{
		"workflow_succeeded": {`{"event":"workflow_succeeded","item":"TASK-9","note":"` + pad + `"}`},
		"workflow_escalated": {`{"event":"workflow_escalated","item":"TASK-8","reason":"` + pad + `"}`},
		"blocked":            {`{"event":"blocked","agent":"coder-a","blockers":["` + pad + `"]}`, `{"event":"blocked","agent":"coder-b","blockers":["second"]}`},
		"failed":             {`{"event":"failed","agent":"coder-c","summary":"` + pad + `"}`},
		"no_ack":             {`{"event":"no_ack","agent":"slow"}`},
	}
	s.Usage = fakeUsage{Fake: true}
	if err := s.tx(ctx, func(tx *sql.Tx) error {
		for ev, list := range payloads {
			for _, p := range list {
				held, err := s.holdIfExhausted(ctx, tx, a.ID, ev, json.RawMessage(p))
				if err != nil {
					return err
				}
				if !held {
					t.Errorf("%s was not held while the kind read exhausted", ev)
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	s.Usage = fakeUsage{} // the limit lifted
	if _, err := s.WakeOnQuotaReset(ctx, Fake, time.Now()); err != nil {
		t.Fatal(err)
	}

	rows, err := s.DB.QueryContext(ctx, `SELECT kind, payload_json FROM messages WHERE to_agent_id = ? AND kind IN ('relay', 'digest')`, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	relays := map[string]bool{}
	var digest string
	for rows.Next() {
		var kind, payload string
		if err := rows.Scan(&kind, &payload); err != nil {
			t.Fatal(err)
		}
		if kind == "relay" {
			relays[payload] = true
		} else {
			digest += payload
		}
	}
	for ev, list := range payloads {
		for _, p := range list {
			switch ev {
			case "no_ack":
				if relays[p] || !strings.Contains(digest, "no_ack x1") {
					t.Errorf("no_ack should stay in the digest only; relay=%v digest=%s", relays[p], digest)
				}
			default:
				if !relays[p] {
					t.Errorf("%s relay did not arrive whole as its own relay message (want payload %.60s…)", ev, p)
				}
				if strings.Contains(digest, ev+" x") {
					t.Errorf("%s also appears as a digest line: %s", ev, digest)
				}
			}
		}
	}
}

// A flood of held outcome relays does not become a flood of relays: the first
// heldPayloadCap arrive whole and the digest counts the rest.
func TestHeldOutcomeRelaysPastTheCapStayInTheDigest(t *testing.T) {
	t.Parallel()
	s, _, fa := newStore(t)
	fa.WakeOK = true
	ctx := context.Background()
	_, a, _, _ := s.StartSpike(ctx, SpikeInput{Name: "Flood", Intent: "feature", Kind: Fake, Model: "fake-1"})
	s.Usage = fakeUsage{Fake: true}
	total := heldPayloadCap + 5
	if err := s.tx(ctx, func(tx *sql.Tx) error {
		for i := range total {
			p := fmt.Sprintf(`{"event":"blocked","agent":"coder-%d"}`, i)
			if held, err := s.holdIfExhausted(ctx, tx, a.ID, "blocked", json.RawMessage(p)); err != nil || !held {
				return fmt.Errorf("hold %d: held=%v err=%v", i, held, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s.Usage = fakeUsage{}
	if _, err := s.WakeOnQuotaReset(ctx, Fake, time.Now()); err != nil {
		t.Fatal(err)
	}
	var relays, digests int
	var digest string
	s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages WHERE to_agent_id = ? AND kind = 'relay'`, a.ID).Scan(&relays)
	s.DB.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(MAX(payload_json), '') FROM messages WHERE to_agent_id = ? AND kind = 'digest'`, a.ID).Scan(&digests, &digest)
	if relays != heldPayloadCap || digests != 1 || !strings.Contains(digest, "blocked x5 ") {
		t.Fatalf("relays = %d, digests = %d, digest = %s; want %d whole relays and one digest line \"blocked x5\"", relays, digests, digest, heldPayloadCap)
	}
}
