package runtime

import (
	"context"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/workflow"
)

// parallelReviewFixture starts build -> review[reviewer, ui_reviewer], lets the
// build complete at the repo head so both reviewers start in one shared review
// worktree, and returns the pieces a test needs.
type parallelReviewFixture struct {
	s                      *Store
	tm                     *fakeTmux
	orch                   Agent
	taskKey, wfID          string
	reviewerID, uiReviewID string
	reviewWT               string
}

func newParallelReviewFixture(t *testing.T) parallelReviewFixture {
	t.Helper()
	ctx := context.Background()
	s, tm, _ := newStore(t)
	spec, err := workflow.Resolve(workflow.Spec{Steps: []workflow.Step{
		{ID: "build", Run: "coder", Gates: []workflow.Gate{workflow.GateCommit}},
		{ID: "review", Review: []string{"reviewer", "ui_reviewer"}, Of: "build",
			Loop: &workflow.Loop{Fix: "build", MaxRounds: 3, OnExhausted: "escalate"}},
	}}, false)
	if err != nil {
		t.Fatal(err)
	}
	orch, taskKey := seedWorkflowTask(t, s, spec)
	wtID, _, _, head := seedOwnedRepoWorktree(t, s, orch)
	st, err := s.StartWorkflow(ctx, orch, StartWorkflowInput{ItemKey: taskKey,
		Worktrees: []WorkflowWorktree{{WorktreeID: wtID, Mode: "rw"}}})
	if err != nil {
		t.Fatal(err)
	}
	coderSes := agentSessionForStep(t, s, st.ID, "build")
	if _, err := s.WriteCheckpoint(ctx, coderSes.ID, CheckpointInput{Kind: CompletedCkp, Summary: "done",
		Git: []GitRef{{Repo: "proj", Branch: "main", SHA: head, Dirty: false}}}); err != nil {
		t.Fatal(err)
	}
	f := parallelReviewFixture{s: s, tm: tm, orch: orch, taskKey: taskKey, wfID: st.ID}
	roleAgent := func(role string) string {
		var id string
		if err := s.DB.QueryRowContext(ctx, `SELECT agent_id FROM workflow_runs
			WHERE workflow_id = ? AND step_id = 'review' AND role = ?`, st.ID, role).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	f.reviewerID, f.uiReviewID = roleAgent("reviewer"), roleAgent("ui_reviewer")
	if err := s.DB.QueryRowContext(ctx, `SELECT review_worktree_id FROM workflow_runs
		WHERE workflow_id = ? AND step_id = 'review' AND role = 'reviewer'`, st.ID).Scan(&f.reviewWT); err != nil {
		t.Fatal(err)
	}
	return f
}

// liveLeases counts the unreleased reservations agentID holds on worktreeID.
func liveLeases(t *testing.T, s *Store, worktreeID, agentID string) int {
	t.Helper()
	var n int
	if err := s.DB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM worktree_reservations
		WHERE worktree_id = ? AND agent_id = ? AND released_at IS NULL`, worktreeID, agentID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// BUG-194: cancelling one of two parallel reviewers and retrying it must
// restart only that role in the same round, in the same review worktree. It
// used to bump the round, start a second reviewer at the unchanged commit and
// remove the worktree the still-active first reviewer was reading.
func TestResumeRetryRestartsOneParallelReviewerInTheSameRound(t *testing.T) {
	t.Parallel()
	f := newParallelReviewFixture(t)
	s, ctx := f.s, context.Background()

	uiReviewer, err := s.agentByID(ctx, f.uiReviewID)
	if err != nil {
		t.Fatal(err)
	}
	f.tm.env[uiReviewer.Name] = map[string]string{"SWARM_SESSION": mustSessionID(t, s, uiReviewer.ID)}
	if _, err := s.Cancel(ctx, uiReviewer.Name, "", ""); err != nil {
		t.Fatal(err)
	}
	if got := workflowStateOf(t, s, f.wfID); got != "escalated" {
		t.Fatalf("setup: workflow state = %s, want escalated", got)
	}

	final, err := s.ResumeWorkflow(ctx, f.orch, ResumeWorkflowInput{ItemKey: f.taskKey, Decision: "retry", Note: "restart the ui review"})
	if err != nil {
		t.Fatal(err)
	}
	if final.State != "running" || final.Round != 1 {
		t.Fatalf("after retry: state %s round %d, want running in round 1", final.State, final.Round)
	}

	var reviewRuns int
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM workflow_runs WHERE workflow_id = ? AND step_id = 'review'`, f.wfID).Scan(&reviewRuns); err != nil {
		t.Fatal(err)
	}
	if reviewRuns != 2 {
		t.Fatalf("review runs = %d, want 2 (one per role, none added for a new round)", reviewRuns)
	}

	// The other reviewer is untouched and still reads the round-1 worktree.
	var reviewerAgent, reviewerState, reviewerWT string
	if err := s.DB.QueryRowContext(ctx, `SELECT COALESCE(agent_id, ''), state, COALESCE(review_worktree_id, '') FROM workflow_runs
		WHERE workflow_id = ? AND step_id = 'review' AND role = 'reviewer'`, f.wfID).Scan(&reviewerAgent, &reviewerState, &reviewerWT); err != nil {
		t.Fatal(err)
	}
	if reviewerAgent != f.reviewerID || reviewerState != "active" || reviewerWT != f.reviewWT {
		t.Fatalf("reviewer run = agent %s state %s wt %s, want the original agent %s active in %s",
			reviewerAgent, reviewerState, reviewerWT, f.reviewerID, f.reviewWT)
	}
	var wtState string
	if err := s.DB.QueryRowContext(ctx, `SELECT state FROM worktrees WHERE id = ?`, f.reviewWT).Scan(&wtState); err != nil {
		t.Fatal(err)
	}
	if wtState != "active" {
		t.Fatalf("round-1 review worktree state = %s, want active", wtState)
	}
	if n := liveLeases(t, s, f.reviewWT, f.reviewerID); n != 1 {
		t.Fatalf("reviewer's lease on the review worktree = %d, want 1 (held)", n)
	}

	// The ui_reviewer runs again, as a live agent in the same worktree.
	var uiAgent, uiState, uiWT string
	if err := s.DB.QueryRowContext(ctx, `SELECT COALESCE(agent_id, ''), state, COALESCE(review_worktree_id, '') FROM workflow_runs
		WHERE workflow_id = ? AND step_id = 'review' AND role = 'ui_reviewer'`, f.wfID).Scan(&uiAgent, &uiState, &uiWT); err != nil {
		t.Fatal(err)
	}
	if uiState != "active" || uiAgent == "" || uiWT != f.reviewWT {
		t.Fatalf("ui_reviewer run = agent %q state %s wt %s, want an active agent in %s", uiAgent, uiState, uiWT, f.reviewWT)
	}
	if ses, err := s.LatestSession(ctx, uiAgent); err != nil || !ses.State.Live() {
		t.Fatalf("restarted ui_reviewer session = %+v err=%v, want live", ses, err)
	}
	if n := liveLeases(t, s, f.reviewWT, uiAgent); n != 1 {
		t.Fatalf("restarted ui_reviewer's lease on the review worktree = %d, want 1", n)
	}
}

// A bump is still needed when the surviving reviewer's row no longer matches the
// build (a stale sha), so the first round's reviewer must be cancelled before
// the round moves on: it may not keep running against a tree the bump removes.
func TestResumeRetryBumpCancelsTheOldRoundsActiveReviewer(t *testing.T) {
	t.Parallel()
	f := newParallelReviewFixture(t)
	s, ctx := f.s, context.Background()

	uiReviewer, err := s.agentByID(ctx, f.uiReviewID)
	if err != nil {
		t.Fatal(err)
	}
	f.tm.env[uiReviewer.Name] = map[string]string{"SWARM_SESSION": mustSessionID(t, s, uiReviewer.ID)}
	if _, err := s.Cancel(ctx, uiReviewer.Name, "", ""); err != nil {
		t.Fatal(err)
	}
	// The sha column is the pre-list signal. A row that lists every head is
	// stale only when a head changes, so the list's first sha moves too.
	if _, err := s.DB.ExecContext(ctx, `UPDATE workflow_runs
		SET sha = 'deadbeef', trees_json = json_replace(trees_json, '$[0].sha', 'deadbeef')
		WHERE workflow_id = ? AND step_id = 'review' AND role = 'reviewer'`, f.wfID); err != nil {
		t.Fatal(err)
	}

	final, err := s.ResumeWorkflow(ctx, f.orch, ResumeWorkflowInput{ItemKey: f.taskKey, Decision: "retry"})
	if err != nil {
		t.Fatal(err)
	}
	if final.Round != 2 {
		t.Fatalf("round = %d, want 2 (the stale reviewer row forces a bump)", final.Round)
	}
	if ses, err := s.LatestSession(ctx, f.reviewerID); err != nil || ses.State.Live() {
		t.Fatalf("round-1 reviewer session = %+v err=%v, want it ended before the round moved on", ses, err)
	}
	var state string
	if err := s.DB.QueryRowContext(ctx, `SELECT state FROM workflow_runs
		WHERE workflow_id = ? AND step_id = 'review' AND round = 1 AND role = 'reviewer'`, f.wfID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "cancelled" {
		t.Fatalf("round-1 reviewer run = %s, want cancelled", state)
	}
}

// Removing a review round's worktrees never pulls a tree out from under an agent
// whose session is still live: the tree and the agent's lease both stay.
func TestRemoveReviewWorktreesSkipsATreeALiveSessionHolds(t *testing.T) {
	t.Parallel()
	f := newParallelReviewFixture(t)
	s, ctx := f.s, context.Background()

	wfRow, ok, err := s.workflowRowByID(ctx, f.wfID)
	if err != nil || !ok {
		t.Fatalf("workflow row: ok=%v err=%v", ok, err)
	}
	for _, id := range []string{f.reviewerID, f.uiReviewID} {
		if n := liveLeases(t, s, f.reviewWT, id); n != 1 {
			t.Fatalf("setup: agent %s lease on the review worktree = %d, want 1", id, n)
		}
	}
	if err := s.removeReviewWorktrees(ctx, wfRow, "review", 1); err != nil {
		t.Fatal(err)
	}
	var wtState string
	if err := s.DB.QueryRowContext(ctx, `SELECT state FROM worktrees WHERE id = ?`, f.reviewWT).Scan(&wtState); err != nil {
		t.Fatal(err)
	}
	if wtState != "active" {
		t.Fatalf("review worktree state = %s, want active (its reviewers are live)", wtState)
	}
	for _, id := range []string{f.reviewerID, f.uiReviewID} {
		if n := liveLeases(t, s, f.reviewWT, id); n != 1 {
			t.Fatalf("agent %s lease on the review worktree = %d, want 1 (still held)", id, n)
		}
	}
}
