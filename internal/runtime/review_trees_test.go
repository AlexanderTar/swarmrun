package runtime

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/ids"
	"github.com/AlexanderTar/swarmrun/internal/workflow"
)

// seedNamedRepo is seedCommitRepo with a caller-chosen repo name, and it
// returns the worktree id the commit gate records.
func seedNamedRepo(t *testing.T, s *Store, coder Agent, name string) (wtID, dir, head string) {
	t.Helper()
	ctx := t.Context()
	dir = gitRepoNoSigning(t)
	commitFile(t, dir, "a.txt", name)
	head = strings.TrimSpace(gitOutput(t, dir, "rev-parse", "HEAD"))
	repoID := ids.New("repo")
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO repos (id, path, name, default_branch, source, created_at, updated_at)
		VALUES (?, ?, ?, 'main', 'manual', 1, 1)`, repoID, dir, name); err != nil {
		t.Fatal(err)
	}
	wtID = seedRWWorktreeAt(t, s, repoID, coder.ID, coder.RootItemID, dir)
	return wtID, dir, head
}

func TestCommitGateStoresEveryRepoHead(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, _, _ := newStore(t)
	coder, ses, workflowID := buildOnly(t, s, workflow.GateCommit)
	appID, _, appHead := seedNamedRepo(t, s, coder, "app")
	chatID, _, chatHead := seedNamedRepo(t, s, coder, "chat")
	if _, err := s.WriteCheckpoint(ctx, ses.ID, CheckpointInput{Kind: CompletedCkp, Summary: "done",
		Git: []GitRef{
			{Repo: "app", Branch: "task/x", SHA: appHead},
			{Repo: "chat", Branch: "task/x", SHA: chatHead},
		}}); err != nil {
		t.Fatalf("two clean repos should pass the commit gate: %v", err)
	}
	var sha, raw string
	if err := s.DB.QueryRowContext(ctx, `SELECT COALESCE(sha, ''), COALESCE(trees_json, '') FROM workflow_runs WHERE workflow_id = ?`,
		workflowID).Scan(&sha, &raw); err != nil {
		t.Fatal(err)
	}
	if sha != appHead {
		t.Fatalf("workflow_runs.sha = %q, want the first repo's HEAD %q", sha, appHead)
	}
	if raw == "" {
		t.Fatalf("trees_json is empty, want both heads %s and %s", appHead, chatHead)
	}
	var trees []struct {
		WorktreeID string `json:"worktree_id"`
		SHA        string `json:"sha"`
	}
	if err := json.Unmarshal([]byte(raw), &trees); err != nil {
		t.Fatalf("trees_json %q: %v", raw, err)
	}
	if len(trees) != 2 || trees[0].WorktreeID != appID || trees[0].SHA != appHead ||
		trees[1].WorktreeID != chatID || trees[1].SHA != chatHead {
		t.Fatalf("trees = %+v, want app %s at %s then chat %s at %s", trees, appID, appHead, chatID, chatHead)
	}
	runs, err := s.loadWorkflowRuns(ctx, workflowID)
	if err != nil {
		t.Fatal(err)
	}
	var heads []string
	for _, run := range runs {
		if run.StepID == "build" {
			heads = run.toRun().Heads
		}
	}
	if !slices.Equal(heads, []string{appHead, chatHead}) {
		t.Fatalf("build heads = %v, want %s then %s", heads, appHead, chatHead)
	}
}

func TestSameRoundRestartSeesChangedSecondHead(t *testing.T) {
	t.Parallel()
	spec, err := workflow.Resolve(workflow.Spec{Template: "ui-tdd-reviewed"}, false)
	if err != nil {
		t.Fatal(err)
	}
	const first, oldSecond, newSecond = "aaaaaaa", "bbbbbbb", "ccccccc"
	trees := func(second string) string {
		return `[{"worktree_id":"wt_app","sha":"` + first + `"},{"worktree_id":"wt_chat","sha":"` + second + `"}]`
	}
	runs := []wfRunRow{
		{ID: "b", StepID: "build", Round: 1, State: "completed", SHA: first, TreesJSON: trees(newSecond)},
		{ID: "r", StepID: "review", Round: 1, Role: "reviewer", State: "failed", SHA: first, TreesJSON: trees(oldSecond)},
		{ID: "u", StepID: "review", Round: 1, Role: "ui_reviewer", State: "completed", Verdict: "pass", SHA: first, TreesJSON: trees(newSecond)},
	}
	if _, ok := sameRoundReviewerRestart(spec, runs, 1); ok {
		t.Fatal("a changed second head restarted the reviewer in place; the review is stale")
	}
}
