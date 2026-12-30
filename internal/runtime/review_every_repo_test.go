package runtime

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/db"
	"github.com/AlexanderTar/swarmrun/internal/ids"
	"github.com/AlexanderTar/swarmrun/internal/workflow"
	"github.com/AlexanderTar/swarmrun/internal/worktree"
)

// repoTree is one rw checkout a review must cover, with the base it branched
// from and the head the reviewer should read.
type repoTree struct {
	id, repoID, dir, base, head, name string
}

func seedOwnedNamedRepo(t *testing.T, s *Store, owner Agent, name string) repoTree {
	t.Helper()
	ctx := t.Context()
	dir := gitRepoNoSigning(t)
	commitFile(t, dir, "a.txt", name+" base")
	base := strings.TrimSpace(gitOutput(t, dir, "rev-parse", "HEAD"))
	commitFile(t, dir, "b.txt", name+" head")
	head := strings.TrimSpace(gitOutput(t, dir, "rev-parse", "HEAD"))
	repoID := ids.New("repo")
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO repos (id, path, name, default_branch, source, created_at, updated_at)
		VALUES (?, ?, ?, 'main', 'manual', 1, 1)`, repoID, dir, name); err != nil {
		t.Fatal(err)
	}
	id := seedRWWorktreeAt(t, s, repoID, owner.ID, owner.RootItemID, dir)
	if _, err := s.DB.ExecContext(ctx, `UPDATE worktrees SET base_sha = ? WHERE id = ?`, base, id); err != nil {
		t.Fatal(err)
	}
	return repoTree{id: id, repoID: repoID, dir: dir, base: base, head: head, name: name}
}

func detachCheckout(t *testing.T, repoDir, sha string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "tree")
	cmd := exec.Command("git", "-C", repoDir, "worktree", "add", "--detach", dir, sha)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v: %s", err, out)
	}
	return dir
}

func parallelReviewSpec(t *testing.T) workflow.Spec {
	t.Helper()
	spec, err := workflow.Resolve(workflow.Spec{Steps: []workflow.Step{
		{ID: "build", Run: "coder"},
		{ID: "review", Review: []string{"reviewer", "ui_reviewer"}, Of: "build"},
	}}, false)
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

func startWith(t *testing.T, s *Store, orch Agent, key string, wts []WorkflowWorktree) wfRow {
	t.Helper()
	ctx := t.Context()
	st, err := s.StartWorkflow(ctx, orch, StartWorkflowInput{ItemKey: key, Worktrees: wts})
	if err != nil {
		t.Fatal(err)
	}
	wf, ok, err := s.workflowRowByID(ctx, st.ID)
	if err != nil || !ok {
		t.Fatalf("workflow row: ok=%v err=%v", ok, err)
	}
	return wf
}

func markBuildDone(t *testing.T, s *Store, workflowID, sha string, trees []runTree) {
	t.Helper()
	var raw any
	if trees != nil {
		b, err := json.Marshal(trees)
		if err != nil {
			t.Fatal(err)
		}
		raw = string(b)
	}
	if _, err := s.DB.ExecContext(t.Context(), `UPDATE workflow_runs SET state = 'completed', sha = ?, trees_json = ?
		WHERE workflow_id = ? AND step_id = 'build'`, sha, raw, workflowID); err != nil {
		t.Fatal(err)
	}
}

func reviewRunsOf(t *testing.T, s *Store, workflowID string) []wfRunRow {
	t.Helper()
	runs, err := s.loadWorkflowRuns(t.Context(), workflowID)
	if err != nil {
		t.Fatal(err)
	}
	var out []wfRunRow
	for _, run := range runs {
		if run.StepID == "review" {
			out = append(out, run)
		}
	}
	return out
}

func activeReviewAt(t *testing.T, s *Store, repoID, sha string) string {
	t.Helper()
	var id string
	err := s.DB.QueryRowContext(t.Context(), `SELECT id FROM worktrees
		WHERE repo_id = ? AND detached_sha = ? AND state = 'active'`, repoID, sha).Scan(&id)
	if err != nil {
		t.Fatalf("no active review tree at %s: %v", workflow.SHA7(sha), err)
	}
	return id
}

func countActiveAt(t *testing.T, s *Store, repoID, sha string) int {
	t.Helper()
	var n int
	if err := s.DB.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM worktrees
		WHERE repo_id = ? AND detached_sha = ? AND state = 'active'`, repoID, sha).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func detachedLine(head, base string) string {
	return "@ " + workflow.SHA7(head) + " (detached, base " + workflow.SHA7(base) + ", ro)"
}

func assertBriefHas(t *testing.T, brief string, lines ...string) {
	t.Helper()
	for _, line := range lines {
		if !strings.Contains(brief, line) {
			t.Fatalf("brief missing %q:\n%s", line, brief)
		}
	}
}

func assertRO(t *testing.T, s *Store, wtID, agentID string) {
	t.Helper()
	var n int
	if err := s.DB.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM worktree_reservations
		WHERE worktree_id = ? AND agent_id = ? AND mode = 'ro' AND released_at IS NULL`,
		wtID, agentID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("agent %s holds %s read-only %d times, want 1", agentID, wtID, n)
	}
}

func reviewInput(owner Agent, tree repoTree) worktree.CreateInput {
	return worktree.CreateInput{RepoID: tree.repoID, RepoPath: tree.dir,
		OwnerAgentID: owner.ID, RootItemID: owner.RootItemID}
}

// The repo that sorts second is the one with the change. Each parallel
// reviewer is briefed on a review tree for both repos, at that repo's own
// sha and base, and holds both read-only. The stored first tree stays the
// one that sorts first by repo name.
func TestReviewersBriefAndShareEveryRepo(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, _, _ := newStore(t)
	orch, key := seedWorkflowTask(t, s, parallelReviewSpec(t))
	app := seedOwnedNamedRepo(t, s, orch, "app")
	chat := seedOwnedNamedRepo(t, s, orch, "chat")
	// Chat is listed first on purpose: the first tree is name order, not this list.
	wf := startWith(t, s, orch, key, []WorkflowWorktree{
		{WorktreeID: chat.id, Mode: "rw"},
		{WorktreeID: app.id, Mode: "rw"},
	})
	markBuildDone(t, s, wf.ID, app.head, []runTree{
		{WorktreeID: app.id, SHA: app.head},
		{WorktreeID: chat.id, SHA: chat.head},
	})
	if err := s.advance(ctx, wf.ID); err != nil {
		t.Fatal(err)
	}

	appReview := activeReviewAt(t, s, app.repoID, app.head)
	chatReview := activeReviewAt(t, s, chat.repoID, chat.head)
	appLine := detachedLine(app.head, app.base)
	chatLine := detachedLine(chat.head, chat.base)
	runs := reviewRunsOf(t, s, wf.ID)
	if len(runs) != 2 {
		t.Fatalf("review runs = %d, want both reviewers", len(runs))
	}
	for _, run := range runs {
		if run.State != "active" || run.AgentID == "" {
			t.Fatalf("%s run = state %s agent %q, want active", run.Role, run.State, run.AgentID)
		}
		if run.ReviewWorktreeID != appReview {
			t.Fatalf("%s review_worktree_id = %s, want the first repo's tree %s", run.Role, run.ReviewWorktreeID, appReview)
		}
		got := run.trees()
		if len(got) != 2 || got[0].ReviewWorktreeID != appReview || got[0].SHA != app.head ||
			got[1].ReviewWorktreeID != chatReview || got[1].SHA != chat.head {
			t.Fatalf("%s trees = %+v, want app %s at %s then chat %s at %s", run.Role, got, appReview, app.head, chatReview, chat.head)
		}
		a, err := s.agentByID(ctx, run.AgentID)
		if err != nil {
			t.Fatal(err)
		}
		assertBriefHas(t, a.Brief, appLine, chatLine)
		assertRO(t, s, appReview, run.AgentID)
		assertRO(t, s, chatReview, run.AgentID)
	}
}

// Two rw checkouts of one repo, at different shas, each get their own review
// tree and their own base.
func TestTwoTreesOfOneRepoAreBothReviewed(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, _, _ := newStore(t)
	orch, key := seedWorkflowTask(t, s, buildReviewSpec(t))
	dir := gitRepoNoSigning(t)
	commitFile(t, dir, "a.txt", "base")
	base := strings.TrimSpace(gitOutput(t, dir, "rev-parse", "HEAD"))
	commitFile(t, dir, "b.txt", "first")
	head1 := strings.TrimSpace(gitOutput(t, dir, "rev-parse", "HEAD"))
	commitFile(t, dir, "c.txt", "second")
	head2 := strings.TrimSpace(gitOutput(t, dir, "rev-parse", "HEAD"))
	dir2 := detachCheckout(t, dir, head2)
	repoID := ids.New("repo")
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO repos (id, path, name, default_branch, source, created_at, updated_at)
		VALUES (?, ?, 'proj', 'main', 'manual', 1, 1)`, repoID, dir); err != nil {
		t.Fatal(err)
	}
	first := seedRWWorktreeAt(t, s, repoID, orch.ID, orch.RootItemID, dir)
	second := seedRWWorktreeAt(t, s, repoID, orch.ID, orch.RootItemID, dir2)
	if _, err := s.DB.ExecContext(ctx, `UPDATE worktrees SET base_sha = ? WHERE id = ?`, base, first); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, `UPDATE worktrees SET base_sha = ? WHERE id = ?`, head1, second); err != nil {
		t.Fatal(err)
	}
	wf := startWith(t, s, orch, key, []WorkflowWorktree{
		{WorktreeID: second, Mode: "rw"},
		{WorktreeID: first, Mode: "rw"},
	})
	markBuildDone(t, s, wf.ID, head1, []runTree{
		{WorktreeID: first, SHA: head1},
		{WorktreeID: second, SHA: head2},
	})
	if err := s.advance(ctx, wf.ID); err != nil {
		t.Fatal(err)
	}

	review1 := activeReviewAt(t, s, repoID, head1)
	review2 := activeReviewAt(t, s, repoID, head2)
	runs := reviewRunsOf(t, s, wf.ID)
	if len(runs) != 1 {
		t.Fatalf("review runs = %d, want 1", len(runs))
	}
	run := runs[0]
	if run.ReviewWorktreeID != review1 {
		t.Fatalf("review_worktree_id = %s, want the first tree %s", run.ReviewWorktreeID, review1)
	}
	got := run.trees()
	if len(got) != 2 || got[0].ReviewWorktreeID != review1 || got[1].ReviewWorktreeID != review2 {
		t.Fatalf("trees = %+v, want %s then %s", got, review1, review2)
	}
	a, err := s.agentByID(ctx, run.AgentID)
	if err != nil {
		t.Fatal(err)
	}
	assertBriefHas(t, a.Brief, detachedLine(head1, base), detachedLine(head2, head1))
	assertRO(t, s, review1, run.AgentID)
	assertRO(t, s, review2, run.AgentID)
}

// A dead review tree is replaced on its own. The sibling tree that is still
// live keeps its id, and the reviewer holds both.
func TestDeadReviewTreeIsReplacedWithoutRecreatingItsSibling(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, _, _ := newStore(t)
	orch, key := seedWorkflowTask(t, s, buildReviewSpec(t))
	app := seedOwnedNamedRepo(t, s, orch, "app")
	chat := seedOwnedNamedRepo(t, s, orch, "chat")
	wf := startWith(t, s, orch, key, []WorkflowWorktree{
		{WorktreeID: app.id, Mode: "rw"},
		{WorktreeID: chat.id, Mode: "rw"},
	})
	markBuildDone(t, s, wf.ID, app.head, []runTree{
		{WorktreeID: app.id, SHA: app.head},
		{WorktreeID: chat.id, SHA: chat.head},
	})
	dead, err := s.Worktree.Review(ctx, reviewInput(orch, app), app.head)
	if err != nil {
		t.Fatal(err)
	}
	live, err := s.Worktree.Review(ctx, reviewInput(orch, chat), chat.head)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, `UPDATE worktrees SET state = 'removed' WHERE id = ?`, dead.ID); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal([]runTree{
		{WorktreeID: app.id, SHA: app.head, ReviewWorktreeID: dead.ID},
		{WorktreeID: chat.id, SHA: chat.head, ReviewWorktreeID: live.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO workflow_runs
		(id, workflow_id, step_id, round, role, state, sha, review_worktree_id, trees_json, created_at)
		VALUES (?, ?, 'review', 1, 'reviewer', 'waiting', ?, ?, ?, ?)`,
		ids.New("wfr"), wf.ID, app.head, dead.ID, string(raw), db.Millis(s.Now())); err != nil {
		t.Fatal(err)
	}
	if err := s.advance(ctx, wf.ID); err != nil {
		t.Fatal(err)
	}

	if n := countActiveAt(t, s, chat.repoID, chat.head); n != 1 {
		t.Fatalf("active review trees at the live sha = %d, want 1", n)
	}
	fresh := activeReviewAt(t, s, app.repoID, app.head)
	if fresh == dead.ID {
		t.Fatalf("the removed review tree %s was reused", dead.ID)
	}
	runs := reviewRunsOf(t, s, wf.ID)
	if len(runs) != 1 || runs[0].AgentID == "" {
		t.Fatalf("review runs = %+v, want one spawned reviewer", runs)
	}
	got := runs[0].trees()
	if len(got) != 2 || got[0].ReviewWorktreeID != fresh || got[1].ReviewWorktreeID != live.ID {
		t.Fatalf("trees = %+v, want a fresh tree %s then the live sibling %s", got, fresh, live.ID)
	}
	a, err := s.agentByID(ctx, runs[0].AgentID)
	if err != nil {
		t.Fatal(err)
	}
	assertBriefHas(t, a.Brief, detachedLine(app.head, app.base), detachedLine(chat.head, chat.base))
	assertRO(t, s, fresh, runs[0].AgentID)
	assertRO(t, s, live.ID, runs[0].AgentID)
}

// The review row was inserted and the daemon died before any review tree was
// stored. The build already recorded both repos. Restarting must check out
// both, not only the repo that sorts first.
func TestWaitingReviewWithoutATreeListUsesTheBuild(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, _, _ := newStore(t)
	orch, key := seedWorkflowTask(t, s, buildReviewSpec(t))
	app := seedOwnedNamedRepo(t, s, orch, "app")
	chat := seedOwnedNamedRepo(t, s, orch, "chat")
	wf := startWith(t, s, orch, key, []WorkflowWorktree{
		{WorktreeID: chat.id, Mode: "rw"},
		{WorktreeID: app.id, Mode: "rw"},
	})
	markBuildDone(t, s, wf.ID, app.head, []runTree{
		{WorktreeID: app.id, SHA: app.head},
		{WorktreeID: chat.id, SHA: chat.head},
	})
	if _, err := s.insertWaitingRun(ctx, wf.ID, "review", 1, "reviewer", app.head); err != nil {
		t.Fatal(err)
	}
	if err := s.advance(ctx, wf.ID); err != nil {
		t.Fatal(err)
	}

	chatN := countActiveAt(t, s, chat.repoID, chat.head)
	runs := reviewRunsOf(t, s, wf.ID)
	if len(runs) != 1 || runs[0].State != "active" {
		t.Fatalf("review runs = %+v, want one active reviewer", runs)
	}
	got := runs[0].trees()
	if chatN != 1 || len(got) != 2 || got[1].SHA != chat.head || got[1].ReviewWorktreeID == "" {
		t.Fatalf("second repo has %d review trees and the row lists %+v; a waiting review with no tree list must take both heads from the build", chatN, got)
	}
	appReview := activeReviewAt(t, s, app.repoID, app.head)
	if got[0].ReviewWorktreeID != appReview || got[0].SHA != app.head {
		t.Fatalf("trees = %+v, want app %s at %s then chat", got, appReview, app.head)
	}
	a, err := s.agentByID(ctx, runs[0].AgentID)
	if err != nil {
		t.Fatal(err)
	}
	assertBriefHas(t, a.Brief, detachedLine(app.head, app.base), detachedLine(chat.head, chat.base))
	assertRO(t, s, appReview, runs[0].AgentID)
	assertRO(t, s, got[1].ReviewWorktreeID, runs[0].AgentID)
}

// Two rw checkouts of one repo at the same sha still get two review trees,
// each with its own base. Sharing one checkout would list that path twice.
func TestTwoTreesOfOneRepoAtTheSameShaAreBothReviewed(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, _, _ := newStore(t)
	orch, key := seedWorkflowTask(t, s, buildReviewSpec(t))
	dir := gitRepoNoSigning(t)
	commitFile(t, dir, "a.txt", "base-a")
	baseA := strings.TrimSpace(gitOutput(t, dir, "rev-parse", "HEAD"))
	commitFile(t, dir, "b.txt", "base-b")
	baseB := strings.TrimSpace(gitOutput(t, dir, "rev-parse", "HEAD"))
	commitFile(t, dir, "c.txt", "shared")
	head := strings.TrimSpace(gitOutput(t, dir, "rev-parse", "HEAD"))
	dir2 := detachCheckout(t, dir, head)
	repoID := ids.New("repo")
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO repos (id, path, name, default_branch, source, created_at, updated_at)
		VALUES (?, ?, 'proj', 'main', 'manual', 1, 1)`, repoID, dir); err != nil {
		t.Fatal(err)
	}
	first := seedRWWorktreeAt(t, s, repoID, orch.ID, orch.RootItemID, dir)
	second := seedRWWorktreeAt(t, s, repoID, orch.ID, orch.RootItemID, dir2)
	if _, err := s.DB.ExecContext(ctx, `UPDATE worktrees SET base_sha = ? WHERE id = ?`, baseA, first); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, `UPDATE worktrees SET base_sha = ? WHERE id = ?`, baseB, second); err != nil {
		t.Fatal(err)
	}
	wf := startWith(t, s, orch, key, []WorkflowWorktree{
		{WorktreeID: second, Mode: "rw"},
		{WorktreeID: first, Mode: "rw"},
	})
	markBuildDone(t, s, wf.ID, head, []runTree{
		{WorktreeID: first, SHA: head},
		{WorktreeID: second, SHA: head},
	})
	if err := s.advance(ctx, wf.ID); err != nil {
		t.Fatal(err)
	}

	if n := countActiveAt(t, s, repoID, head); n != 2 {
		t.Fatalf("active review trees at %s = %d, want 2 (one per rw tree)", workflow.SHA7(head), n)
	}
	runs := reviewRunsOf(t, s, wf.ID)
	if len(runs) != 1 {
		t.Fatalf("review runs = %d, want 1", len(runs))
	}
	got := runs[0].trees()
	if len(got) != 2 || got[0].ReviewWorktreeID == "" || got[0].ReviewWorktreeID == got[1].ReviewWorktreeID {
		t.Fatalf("trees = %+v, want two different review trees at %s", got, head)
	}
	a, err := s.agentByID(ctx, runs[0].AgentID)
	if err != nil {
		t.Fatal(err)
	}
	assertBriefHas(t, a.Brief, detachedLine(head, baseA), detachedLine(head, baseB))
	var path0, path1 string
	if err := s.DB.QueryRowContext(ctx, `SELECT path FROM worktrees WHERE id = ?`, got[0].ReviewWorktreeID).Scan(&path0); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.QueryRowContext(ctx, `SELECT path FROM worktrees WHERE id = ?`, got[1].ReviewWorktreeID).Scan(&path1); err != nil {
		t.Fatal(err)
	}
	if path0 == path1 || !strings.Contains(a.Brief, path0) || !strings.Contains(a.Brief, path1) {
		t.Fatalf("brief lists one checkout path twice:\n%s", a.Brief)
	}
	assertRO(t, s, got[0].ReviewWorktreeID, runs[0].AgentID)
	assertRO(t, s, got[1].ReviewWorktreeID, runs[0].AgentID)
}

// A review checkout the orchestrator made itself, at the sha this step will
// review, is not this workflow's tree. Cancelling must leave it in place.
func TestForeignReviewCheckoutSurvivesCancel(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, _, _ := newStore(t)
	orch, key := seedWorkflowTask(t, s, buildReviewSpec(t))
	app := seedOwnedNamedRepo(t, s, orch, "app")
	foreign, err := s.Worktree.Review(ctx, reviewInput(orch, app), app.head)
	if err != nil {
		t.Fatal(err)
	}
	wf := startWith(t, s, orch, key, []WorkflowWorktree{{WorktreeID: app.id, Mode: "rw"}})
	markBuildDone(t, s, wf.ID, app.head, []runTree{{WorktreeID: app.id, SHA: app.head}})
	if err := s.advance(ctx, wf.ID); err != nil {
		t.Fatal(err)
	}

	runs := reviewRunsOf(t, s, wf.ID)
	if len(runs) != 1 || runs[0].ReviewWorktreeID == "" {
		t.Fatalf("review runs = %+v, want one row with its own review tree", runs)
	}
	if runs[0].ReviewWorktreeID == foreign.ID {
		t.Fatalf("review row adopted the foreign checkout %s", foreign.ID)
	}
	if _, err := s.CancelWorkflow(ctx, orch, key, "", ""); err != nil {
		t.Fatal(err)
	}
	wantTreeState(t, s, foreign.ID, "active")
	wantTreeState(t, s, runs[0].ReviewWorktreeID, "removed")
}

// A half-written review row recorded the first tree and left a checkout at
// the second sha that this step never stored. Replay reuses the recorded
// tree, checks out a new one for the missing source, and leaves the other
// checkout alone.
func TestReplayLeavesAnUnrecordedReviewTreeAlone(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, _, _ := newStore(t)
	orch, key := seedWorkflowTask(t, s, buildReviewSpec(t))
	app := seedOwnedNamedRepo(t, s, orch, "app")
	chat := seedOwnedNamedRepo(t, s, orch, "chat")
	wf := startWith(t, s, orch, key, []WorkflowWorktree{
		{WorktreeID: app.id, Mode: "rw"},
		{WorktreeID: chat.id, Mode: "rw"},
	})
	markBuildDone(t, s, wf.ID, app.head, []runTree{
		{WorktreeID: app.id, SHA: app.head},
		{WorktreeID: chat.id, SHA: chat.head},
	})
	appRev, err := s.Worktree.Review(ctx, reviewInput(orch, app), app.head)
	if err != nil {
		t.Fatal(err)
	}
	chatRev, err := s.Worktree.Review(ctx, reviewInput(orch, chat), chat.head)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal([]runTree{
		{WorktreeID: app.id, SHA: app.head, ReviewWorktreeID: appRev.ID},
		{WorktreeID: chat.id, SHA: chat.head},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO workflow_runs
		(id, workflow_id, step_id, round, role, state, sha, review_worktree_id, trees_json, created_at)
		VALUES (?, ?, 'review', 1, 'reviewer', 'waiting', ?, ?, ?, ?)`,
		ids.New("wfr"), wf.ID, app.head, appRev.ID, string(raw), db.Millis(s.Now())); err != nil {
		t.Fatal(err)
	}
	it, err := s.itemByIDForEngine(ctx, wf.ItemID)
	if err != nil {
		t.Fatal(err)
	}
	action := workflow.Action{Kind: workflow.ActionSpawn, StepID: "review", Roles: []string{"reviewer"}, Round: 1, SHA: app.head}
	if err := s.applySpawn(ctx, wf, it, action); err != nil {
		t.Fatal(err)
	}

	runs := reviewRunsOf(t, s, wf.ID)
	if len(runs) != 1 {
		t.Fatalf("review runs = %d, want 1", len(runs))
	}
	got := runs[0].trees()
	if len(got) != 2 || got[0].ReviewWorktreeID != appRev.ID || got[1].ReviewWorktreeID == "" || got[1].ReviewWorktreeID == chatRev.ID {
		t.Fatalf("replay left the trees as %+v, want the recorded %s and a new checkout, not %s", got, appRev.ID, chatRev.ID)
	}
	wantTreeState(t, s, chatRev.ID, "active")
	if n := countActiveAt(t, s, app.repoID, app.head); n != 1 {
		t.Fatalf("active review trees at the first sha = %d, want 1", n)
	}
	if n := countActiveAt(t, s, chat.repoID, chat.head); n != 2 {
		t.Fatalf("active review trees at the second sha = %d, want the unrecorded checkout and a new one", n)
	}
}

// A review row written before trees were stored, with only review_worktree_id,
// still reviews that one tree and a replay does not add another.
func TestReviewRowWithoutTreesStillHasOneWorktree(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, _, _ := newStore(t)
	orch, key := seedWorkflowTask(t, s, buildReviewSpec(t))
	wtID, repoID, _, head := seedOwnedRepoWorktree(t, s, orch)
	wf := startWith(t, s, orch, key, []WorkflowWorktree{{WorktreeID: wtID, Mode: "rw"}})
	markBuildDone(t, s, wf.ID, head, nil)
	if err := s.advance(ctx, wf.ID); err != nil {
		t.Fatal(err)
	}
	if n := countActiveAt(t, s, repoID, head); n != 1 {
		t.Fatalf("active review trees = %d, want 1", n)
	}
	it, err := s.itemByIDForEngine(ctx, wf.ItemID)
	if err != nil {
		t.Fatal(err)
	}
	action := workflow.Action{Kind: workflow.ActionSpawn, StepID: "review", Roles: []string{"reviewer"}, Round: 1, SHA: head}
	if err := s.applySpawn(ctx, wf, it, action); err != nil {
		t.Fatal(err)
	}
	if n := countActiveAt(t, s, repoID, head); n != 1 {
		t.Fatalf("replay created another review tree: %d active, want 1", n)
	}
	runs := reviewRunsOf(t, s, wf.ID)
	if len(runs) != 1 || runs[0].ReviewWorktreeID == "" {
		t.Fatalf("review run = %+v, want one row with a review worktree", runs)
	}
	a, err := s.agentByID(ctx, runs[0].AgentID)
	if err != nil {
		t.Fatal(err)
	}
	want := "@ " + workflow.SHA7(head) + " (detached, base abc1234, ro)"
	assertBriefHas(t, a.Brief, want)
	if n := strings.Count(a.Brief, "(detached"); n != 1 {
		t.Fatalf("brief lists %d review trees, want 1:\n%s", n, a.Brief)
	}
}

// Cancelling the only reviewer escalates, and the retry runs the review in
// the next round while the build stays in the earlier one. The new reviewer
// still gets both repos, each at its own sha, and holds both read-only.
func TestResumeRetryAfterCancelReviewsBothRepos(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, tm, _ := newStore(t)
	orch, key := seedWorkflowTask(t, s, buildReviewSpec(t))
	app := seedOwnedNamedRepo(t, s, orch, "app")
	chat := seedOwnedNamedRepo(t, s, orch, "chat")
	wf := startWith(t, s, orch, key, []WorkflowWorktree{
		{WorktreeID: chat.id, Mode: "rw"},
		{WorktreeID: app.id, Mode: "rw"},
	})
	markBuildDone(t, s, wf.ID, app.head, []runTree{
		{WorktreeID: app.id, SHA: app.head},
		{WorktreeID: chat.id, SHA: chat.head},
	})
	if err := s.advance(ctx, wf.ID); err != nil {
		t.Fatal(err)
	}
	runs := reviewRunsOf(t, s, wf.ID)
	if len(runs) != 1 || runs[0].Round != 1 || runs[0].AgentID == "" {
		t.Fatalf("setup: review runs = %+v, want one active round-1 reviewer", runs)
	}
	reviewer, err := s.agentByID(ctx, runs[0].AgentID)
	if err != nil {
		t.Fatal(err)
	}
	tm.env[reviewer.Name] = map[string]string{"SWARM_SESSION": mustSessionID(t, s, reviewer.ID)}
	if _, err := s.Cancel(ctx, reviewer.Name, "", ""); err != nil {
		t.Fatal(err)
	}
	if got := workflowStateOf(t, s, wf.ID); got != "escalated" {
		t.Fatalf("workflow state = %s, want escalated", got)
	}

	final, err := s.ResumeWorkflow(ctx, orch, ResumeWorkflowInput{ItemKey: key, Decision: "retry"})
	if err != nil {
		t.Fatal(err)
	}
	if final.Round != 2 || final.State != "running" {
		t.Fatalf("after retry: state %s round %d, want running in round 2", final.State, final.Round)
	}
	var again wfRunRow
	for _, run := range reviewRunsOf(t, s, wf.ID) {
		if run.Round == 2 {
			again = run
		}
	}
	if again.State != "active" || again.AgentID == "" {
		t.Fatalf("round-2 review = %+v, want an active reviewer", again)
	}
	got := again.trees()
	if len(got) != 2 || got[0].SHA != app.head || got[1].SHA != chat.head ||
		got[0].ReviewWorktreeID == "" || got[1].ReviewWorktreeID == "" {
		t.Fatalf("round-2 trees = %+v, want app at %s and chat at %s, each with its own review tree", got, app.head, chat.head)
	}
	appReview := activeReviewAt(t, s, app.repoID, app.head)
	chatReview := activeReviewAt(t, s, chat.repoID, chat.head)
	if got[0].ReviewWorktreeID != appReview || got[1].ReviewWorktreeID != chatReview {
		t.Fatalf("round-2 trees = %+v, want app %s then chat %s", got, appReview, chatReview)
	}
	if again.ReviewWorktreeID != appReview {
		t.Fatalf("review_worktree_id = %s, want the first repo's tree %s", again.ReviewWorktreeID, appReview)
	}
	if n := countActiveAt(t, s, app.repoID, app.head); n != 1 {
		t.Fatalf("active review trees of app = %d, want 1", n)
	}
	if n := countActiveAt(t, s, chat.repoID, chat.head); n != 1 {
		t.Fatalf("active review trees of chat = %d, want 1", n)
	}
	a, err := s.agentByID(ctx, again.AgentID)
	if err != nil {
		t.Fatal(err)
	}
	assertBriefHas(t, a.Brief, detachedLine(app.head, app.base), detachedLine(chat.head, chat.base))
	assertRO(t, s, appReview, again.AgentID)
	assertRO(t, s, chatReview, again.AgentID)
}

// The second repo's checkout fails. A second advance must reuse the first
// repo's tree instead of creating another. Once the path works, one advance
// finishes the set, and cancel removes both.
func TestReviewRecordsATreeBeforeTheNextCheckoutFails(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, _, _ := newStore(t)
	orch, key := seedWorkflowTask(t, s, buildReviewSpec(t))
	app := seedOwnedNamedRepo(t, s, orch, "app")
	chat := seedOwnedNamedRepo(t, s, orch, "chat")
	wf := startWith(t, s, orch, key, []WorkflowWorktree{
		{WorktreeID: app.id, Mode: "rw"},
		{WorktreeID: chat.id, Mode: "rw"},
	})
	markBuildDone(t, s, wf.ID, app.head, []runTree{
		{WorktreeID: app.id, SHA: app.head},
		{WorktreeID: chat.id, SHA: chat.head},
	})
	if _, err := s.DB.ExecContext(ctx, `UPDATE repos SET path = ? WHERE id = ?`, chat.dir+"-missing", chat.repoID); err != nil {
		t.Fatal(err)
	}
	if err := s.advance(ctx, wf.ID); err == nil {
		t.Fatal("advance succeeded, want the second repo's checkout to fail")
	}
	if err := s.advance(ctx, wf.ID); err == nil {
		t.Fatal("second advance succeeded, want the second repo's checkout to fail again")
	}
	if n := countActiveAt(t, s, app.repoID, app.head); n != 1 {
		t.Fatalf("active review trees of the first repo = %d after two failed advances, want 1 (the checkout must be recorded and reused)", n)
	}
	if n := countActiveAt(t, s, chat.repoID, chat.head); n != 0 {
		t.Fatalf("active review trees of the broken repo = %d, want 0", n)
	}
	runs := reviewRunsOf(t, s, wf.ID)
	if len(runs) != 1 {
		t.Fatalf("review runs = %d, want the one waiting row", len(runs))
	}
	got := runs[0].trees()
	if len(got) != 2 || got[0].ReviewWorktreeID == "" || got[0].SHA != app.head || got[1].SHA != chat.head || got[1].ReviewWorktreeID != "" {
		t.Fatalf("trees after the failed checkout = %+v, want the first repo recorded and the second still listed", got)
	}
	if runs[0].ReviewWorktreeID != got[0].ReviewWorktreeID {
		t.Fatalf("review_worktree_id = %s, want the first tree %s", runs[0].ReviewWorktreeID, got[0].ReviewWorktreeID)
	}

	if _, err := s.DB.ExecContext(ctx, `UPDATE repos SET path = ? WHERE id = ?`, chat.dir, chat.repoID); err != nil {
		t.Fatal(err)
	}
	if err := s.advance(ctx, wf.ID); err != nil {
		t.Fatal(err)
	}
	appReview := activeReviewAt(t, s, app.repoID, app.head)
	chatReview := activeReviewAt(t, s, chat.repoID, chat.head)
	if appReview != got[0].ReviewWorktreeID {
		t.Fatalf("first repo's review tree changed from %s to %s", got[0].ReviewWorktreeID, appReview)
	}
	runs = reviewRunsOf(t, s, wf.ID)
	if len(runs) != 1 || runs[0].State != "active" {
		t.Fatalf("review runs = %+v, want the same row now active", runs)
	}
	got = runs[0].trees()
	if len(got) != 2 || got[0].ReviewWorktreeID != appReview || got[1].ReviewWorktreeID != chatReview {
		t.Fatalf("trees = %+v, want %s then %s", got, appReview, chatReview)
	}
	if runs[0].ReviewWorktreeID != appReview {
		t.Fatalf("review_worktree_id = %s, want the first repo's tree %s", runs[0].ReviewWorktreeID, appReview)
	}
	if n := countActiveAt(t, s, app.repoID, app.head); n != 1 {
		t.Fatalf("active review trees of the first repo = %d, want 1", n)
	}
	if n := countActiveAt(t, s, chat.repoID, chat.head); n != 1 {
		t.Fatalf("active review trees of the second repo = %d, want 1", n)
	}

	if _, err := s.CancelWorkflow(ctx, orch, key, "", ""); err != nil {
		t.Fatal(err)
	}
	if n := countActiveAt(t, s, app.repoID, app.head); n != 0 {
		t.Fatalf("active review trees of the first repo after cancel = %d, want 0", n)
	}
	if n := countActiveAt(t, s, chat.repoID, chat.head); n != 0 {
		t.Fatalf("active review trees of the second repo after cancel = %d, want 0", n)
	}
}
