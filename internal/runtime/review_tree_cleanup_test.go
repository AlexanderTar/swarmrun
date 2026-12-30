package runtime

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/workflow"
	"github.com/AlexanderTar/swarmrun/internal/worktree"
)

// startedTwoRepoReview runs a build to completion across two repos and spawns
// the reviewer, who then holds a review tree for each.
func startedTwoRepoReview(t *testing.T, s *Store) (orch Agent, key string, wf wfRow, ids [2]string) {
	t.Helper()
	ctx := t.Context()
	orch, key = seedWorkflowTask(t, s, buildReviewSpec(t))
	app := seedOwnedNamedRepo(t, s, orch, "app")
	chat := seedOwnedNamedRepo(t, s, orch, "chat")
	wf = startWith(t, s, orch, key, []WorkflowWorktree{
		{WorktreeID: app.id, Mode: "rw"},
		{WorktreeID: chat.id, Mode: "rw"},
	})
	markBuildDone(t, s, wf.ID, app.head, []runTree{
		{WorktreeID: app.id, SHA: app.head},
		{WorktreeID: chat.id, SHA: chat.head},
	})
	if err := s.advance(ctx, wf.ID); err != nil {
		t.Fatal(err)
	}
	runs := reviewRunsOf(t, s, wf.ID)
	if len(runs) != 1 {
		t.Fatalf("setup: review runs = %d, want 1", len(runs))
	}
	trees := runs[0].trees()
	if len(trees) != 2 || trees[0].ReviewWorktreeID == "" || trees[1].ReviewWorktreeID == "" {
		t.Fatalf("setup: trees = %+v, want two review trees", trees)
	}
	return orch, key, wf, [2]string{trees[0].ReviewWorktreeID, trees[1].ReviewWorktreeID}
}

func wantTreeState(t *testing.T, s *Store, id, want string) {
	t.Helper()
	var state string
	if err := s.DB.QueryRowContext(t.Context(), `SELECT state FROM worktrees WHERE id = ?`, id).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != want {
		t.Fatalf("review tree %s state = %s, want %s", id, state, want)
	}
}

// A fix round drops every review tree of the finished round, not only the
// first repo's.
func TestFixRoundRemovesEveryReviewTree(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, _, _ := newStore(t)
	_, _, wf, ids := startedTwoRepoReview(t, s)
	if _, err := s.DB.ExecContext(ctx, `UPDATE workflow_runs SET state = 'completed'
		WHERE workflow_id = ? AND step_id = 'review'`, wf.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.removeReviewWorktrees(ctx, wf, "review", 1); err != nil {
		t.Fatal(err)
	}
	wantTreeState(t, s, ids[0], "removed")
	wantTreeState(t, s, ids[1], "removed")
}

// Finishing the workflow removes every review tree.
func TestSucceedRemovesEveryReviewTree(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, _, _ := newStore(t)
	_, _, wf, ids := startedTwoRepoReview(t, s)
	it, err := s.itemByIDForEngine(ctx, wf.ItemID)
	if err != nil {
		t.Fatal(err)
	}
	runs, err := s.loadWorkflowRuns(ctx, wf.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.applySucceed(ctx, wf, it, workflow.Action{SHA: runs[0].SHA}, runs); err != nil {
		t.Fatal(err)
	}
	wantTreeState(t, s, ids[0], "removed")
	wantTreeState(t, s, ids[1], "removed")
}

// Cancelling the workflow removes every review tree.
func TestCancelRemovesEveryReviewTree(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, _, _ := newStore(t)
	orch, key, _, ids := startedTwoRepoReview(t, s)
	if _, err := s.CancelWorkflow(ctx, orch, key, "", ""); err != nil {
		t.Fatal(err)
	}
	wantTreeState(t, s, ids[0], "removed")
	wantTreeState(t, s, ids[1], "removed")
}

// Accepting or failing an escalated workflow removes every review tree.
func TestResumeAcceptOrFailRemovesEveryReviewTree(t *testing.T) {
	t.Parallel()
	for _, decision := range []string{"accept", "fail"} {
		t.Run(decision, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s, _, _ := newStore(t)
			orch, key, wf, ids := startedTwoRepoReview(t, s)
			mustExec(t, s.DB, `UPDATE workflow_runs SET state = 'completed', verdict = 'changes_requested'
				WHERE workflow_id = ? AND step_id = 'review'`, wf.ID)
			mustExec(t, s.DB, `UPDATE workflows SET state = 'escalated', escalation = 'rounds used up' WHERE id = ?`, wf.ID)
			if _, err := s.ResumeWorkflow(ctx, orch, ResumeWorkflowInput{ItemKey: key, Decision: decision, Note: "decided"}); err != nil {
				t.Fatal(err)
			}
			wantTreeState(t, s, ids[0], "removed")
			wantTreeState(t, s, ids[1], "removed")
		})
	}
}

// A reviewer whose session is still live keeps every tree they were given.
func TestLiveReviewerKeepsEverySharedTree(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, _, _ := newStore(t)
	_, _, wf, ids := startedTwoRepoReview(t, s)
	runs := reviewRunsOf(t, s, wf.ID)
	ses, err := s.LatestSession(ctx, runs[0].AgentID)
	if err != nil || !ses.State.Live() {
		t.Fatalf("setup: reviewer session = %+v err=%v, want live", ses, err)
	}
	if err := s.removeReviewWorktrees(ctx, wf, "review", 1); err != nil {
		t.Fatal(err)
	}
	wantTreeState(t, s, ids[0], "active")
	wantTreeState(t, s, ids[1], "active")
}

// A queued review names its second tree only in the tree list. Reclaim must
// leave that tree alone, the same as the one in review_worktree_id.
func TestReclaimKeepsQueuedRunsSecondTree(t *testing.T) {
	t.Parallel()
	s, _, at := clockStore(t)
	ctx := t.Context()
	first, root := seedReviewTree(t, s, "root_o")
	var repoID, repoPath string
	if err := s.DB.QueryRowContext(ctx, `SELECT wt.repo_id, r.path FROM worktrees wt
		JOIN repos r ON r.id = wt.repo_id WHERE wt.id = ?`, first.ID).Scan(&repoID, &repoPath); err != nil {
		t.Fatal(err)
	}
	commitFile(t, repoPath, "b.txt", "second")
	sha := strings.TrimSpace(gitOutput(t, repoPath, "rev-parse", "HEAD"))
	second, err := s.Worktree.Review(ctx, worktree.CreateInput{RepoID: repoID, RepoPath: repoPath,
		OwnerAgentID: "root_o", RootItemID: root}, sha)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal([]runTree{
		{WorktreeID: "wt_app", SHA: first.DetachedSHA, ReviewWorktreeID: first.ID},
		{WorktreeID: "wt_chat", SHA: sha, ReviewWorktreeID: second.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, s.DB, `INSERT INTO workflows (id, item_id, root_item_id, owner_agent_id, state, worktrees_json, created_at, updated_at)
		VALUES ('wf_two', ?, ?, 'root_o', 'running', '[]', 1, 1)`, root, root)
	mustExec(t, s.DB, `INSERT INTO workflow_runs
		(id, workflow_id, step_id, round, role, state, review_worktree_id, trees_json, created_at)
		VALUES ('run_two', 'wf_two', 'review', 1, 'reviewer', 'waiting', ?, ?, 1)`, first.ID, string(raw))
	at.Advance(2 * time.Hour)
	if err := s.ReclaimWorktrees(ctx); err != nil {
		t.Fatal(err)
	}
	if state, _ := reclaimWorktreeState(t, s, second.ID); state != "active" {
		t.Fatalf("queued run's second review tree state = %s, want active", state)
	}
	if state, _ := reclaimWorktreeState(t, s, first.ID); state != "active" {
		t.Fatalf("queued run's first review tree state = %s, want active", state)
	}
}
