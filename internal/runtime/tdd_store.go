package runtime

import (
	"context"
	"database/sql"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/db"
	"github.com/AlexanderTar/swarmrun/internal/items"
	"github.com/AlexanderTar/swarmrun/internal/workflow"
)

// storeTDDRepo is the production tddRepo: the queries the gate ran inline
// before the interface existed, inside the checkpoint's transaction. The
// DB-backed TDDGate tests are its contract.
type storeTDDRepo struct {
	s  *Store
	tx *sql.Tx
}

func (r storeTDDRepo) PriorVerify(ctx context.Context, agentID string, since time.Time) ([]Verify, error) {
	return r.s.verifySince(ctx, r.tx, agentID, since)
}

func (r storeTDDRepo) CarriedEvidence(ctx context.Context, itemID, currentWorkflowID string) ([]Verify, error) {
	return r.s.carriedEvidence(ctx, r.tx, itemID, currentWorkflowID)
}

func (r storeTDDRepo) RunSpec(ctx context.Context, it items.Item, run workflowRun) (workflow.Spec, error) {
	return r.s.runSpec(ctx, it, run)
}

func (r storeTDDRepo) StepStart(ctx context.Context, run workflowRun, agentID string) (time.Time, error) {
	var ms int64
	err := r.tx.QueryRowContext(ctx, `SELECT COALESCE(MIN(created_at), ?) FROM workflow_runs
		WHERE workflow_id = ? AND step_id = ? AND agent_id = ?`,
		db.Millis(run.CreatedAt), run.WorkflowID, run.StepID, agentID).Scan(&ms)
	return db.FromMillis(ms), err
}

func (r storeTDDRepo) FixRoundFindings(ctx context.Context, run workflowRun, reviewStepID string) (reviewRound, error) {
	return r.s.fixRoundFindings(ctx, r.tx, run, reviewStepID)
}

func (r storeTDDRepo) CarryFromEarlier(ctx context.Context, run workflowRun, a Agent, in CheckpointInput, entries []Verify, left []int, proofOf func(int) string) ([]int, error) {
	return r.s.carryFromEarlierAgents(ctx, r.tx, run, a, in, entries, left, proofOf)
}
