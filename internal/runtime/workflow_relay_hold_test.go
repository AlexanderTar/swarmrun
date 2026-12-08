package runtime

import (
	"context"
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
// truncated digest line. Only a recipient that is idle (no open turn, no hook in
// the last three minutes) has its relays held.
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
