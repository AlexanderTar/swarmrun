package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/ids"
	"github.com/AlexanderTar/swarmrun/internal/workflow"
)

// A spawned worker is committed together with its assignment message; the
// session is started after that commit (and recovered by reconcile if it fails).
const unassignedWorkers = `SELECT COUNT(*) FROM agents a WHERE a.role = 'coder' AND NOT EXISTS
	(SELECT 1 FROM messages m WHERE m.to_agent_id = a.id AND m.kind = 'assignment')`

func TestFaultSweepSpawn(t *testing.T) {
	t.Parallel()
	surfaced := sweepFaults(t, 120, func(t *testing.T) (*Store, func(context.Context) error, func(context.Context) error) {
		s, _, _ := newStore(t)
		ep := seedEpicWithTask(t, s)
		orch, _, err := s.StartOrchestrator(context.Background(), OrchestratorInput{ItemKey: ep.Key, Kind: Fake, Model: "fake-1"})
		if err != nil {
			t.Fatal(err)
		}
		op := func(ctx context.Context) error {
			_, _, err := s.Spawn(ctx, SpawnInput{ItemKey: "TASK-1", Role: RoleCoder, Kind: Fake, Model: "fake-1",
				ParentAgentID: orch.ID, Brief: BriefInput{Objective: "build it"}})
			return err
		}
		return s, op, func(context.Context) error { return wantCount(s, unassignedWorkers, 0) }
	})
	if surfaced == 0 {
		t.Fatal("no injected fault surfaced as an error from Spawn")
	}
}

// mkSweep adapts a (store, op) pair plus a state invariant into a faultCase;
// every sweep also demands no dangling foreign keys.
func mkSweep(s *Store, op func(context.Context) error, inv func() error) (*Store, func(context.Context) error, func(context.Context) error) {
	return s, op, func(context.Context) error {
		if inv != nil {
			if err := inv(); err != nil {
				return err
			}
		}
		return fkClean(s)
	}
}

// sweepOK runs a sweep and requires at least one injected fault to surface
// as the op's own error: the op does not swallow DB failures wholesale.
func sweepOK(t *testing.T, maxN int, mk faultCase) {
	t.Helper()
	if sweepFaults(t, maxN, mk) == 0 {
		t.Fatal("no injected fault surfaced as an error")
	}
}

func TestFaultSweepStartSpikeAndCancel(t *testing.T) {
	t.Parallel()
	sweepOK(t, 150, func(t *testing.T) (*Store, func(context.Context) error, func(context.Context) error) {
		s, _, _ := newStore(t)
		return mkSweep(s, func(ctx context.Context) error {
			_, _, _, err := s.StartSpike(ctx, SpikeInput{Name: "Sweep", Intent: "feature", Kind: Fake, Model: "fake-1"})
			return err
		}, func() error {
			return wantCount(s, `SELECT COUNT(*) FROM agents a WHERE NOT EXISTS (SELECT 1 FROM messages m WHERE m.to_agent_id = a.id AND m.kind = 'assignment')`, 0)
		})
	})
	sweepOK(t, 80, func(t *testing.T) (*Store, func(context.Context) error, func(context.Context) error) {
		s, _, _ := newStore(t)
		_, w, _ := worker(t, s)
		return mkSweep(s, func(ctx context.Context) error {
			_, err := s.Cancel(ctx, w.Name, "", "")
			return err
		}, func() error {
			// Cancel is all-or-nothing on the agent row: never half 'finished'
			// without its finished_at stamp.
			return wantCount(s, `SELECT COUNT(*) FROM agents WHERE id = ? AND state = 'finished' AND finished_at IS NULL`, 0, w.ID)
		})
	})
}

func TestFaultSweepRetry(t *testing.T) {
	t.Parallel()
	sweepOK(t, 120, func(t *testing.T) (*Store, func(context.Context) error, func(context.Context) error) {
		s, _, _ := newStore(t)
		_, w, wSes := worker(t, s)
		if err := s.SetSessionState(context.Background(), wSes.ID, Crashed); err != nil {
			t.Fatal(err)
		}
		return mkSweep(s, func(ctx context.Context) error {
			_, err := s.Retry(ctx, w.Name, "pick it back up", "", "")
			return err
		}, nil)
	})
}

func TestFaultSweepPauseResume(t *testing.T) {
	t.Parallel()
	sweepOK(t, 80, func(t *testing.T) (*Store, func(context.Context) error, func(context.Context) error) {
		s, _, _ := newStore(t)
		_, w, _ := worker(t, s)
		return mkSweep(s, func(ctx context.Context) error {
			_, err := s.Pause(ctx, w.Name, "session")
			return err
		}, func() error {
			// A pause is a state change plus its control message, or neither.
			return wantCount(s, `SELECT COUNT(*) FROM sessions se WHERE se.agent_id = ? AND se.state = 'pause_requested'
				AND NOT EXISTS (SELECT 1 FROM messages m WHERE m.to_agent_id = se.agent_id AND m.kind = 'control')`, 0, w.ID)
		})
	})
	sweepOK(t, 120, func(t *testing.T) (*Store, func(context.Context) error, func(context.Context) error) {
		s, _, _ := newStore(t)
		_, w, wSes := worker(t, s)
		if _, err := s.DB.ExecContext(context.Background(),
			`UPDATE sessions SET state = 'paused', provider_session_id = 'p1' WHERE id = ?`, wSes.ID); err != nil {
			t.Fatal(err)
		}
		return mkSweep(s, func(ctx context.Context) error {
			_, err := s.Resume(ctx, w.Name, "", "")
			return err
		}, nil)
	})
}

func TestFaultSweepAskAndAnswer(t *testing.T) {
	t.Parallel()
	sweepOK(t, 80, func(t *testing.T) (*Store, func(context.Context) error, func(context.Context) error) {
		s, _, _ := newStore(t)
		_, a, _, err := s.StartSpike(context.Background(), SpikeInput{Name: "Ask", Intent: "feature", Kind: Fake, Model: "fake-1"})
		if err != nil {
			t.Fatal(err)
		}
		ses, _ := s.LatestSession(context.Background(), a.ID)
		return mkSweep(s, func(ctx context.Context) error {
			_, err := s.Ask(ctx, ses.ID, AskInput{Kind: "question", Prompt: "Keep the email?"})
			return err
		}, func() error {
			return wantCount(s, `SELECT COUNT(*) FROM requests WHERE state <> 'open'`, 0)
		})
	})
	sweepOK(t, 80, func(t *testing.T) (*Store, func(context.Context) error, func(context.Context) error) {
		s, _, _ := newStore(t)
		_, a, _, err := s.StartSpike(context.Background(), SpikeInput{Name: "Answer", Intent: "feature", Kind: Fake, Model: "fake-1"})
		if err != nil {
			t.Fatal(err)
		}
		ses, _ := s.LatestSession(context.Background(), a.ID)
		req, err := s.Ask(context.Background(), ses.ID, AskInput{Kind: "question", Prompt: "Keep the email?"})
		if err != nil {
			t.Fatal(err)
		}
		return mkSweep(s, func(ctx context.Context) error {
			_, err := s.Answer(ctx, req.ID, "Yes.", "board")
			return err
		}, func() error {
			// An answered request always has its user_answer message.
			return wantCount(s, `SELECT COUNT(*) FROM requests r WHERE r.id = ? AND r.state = 'answered'
				AND NOT EXISTS (SELECT 1 FROM messages m WHERE m.request_id = r.id AND m.kind = 'user_answer')`, 0, req.ID)
		})
	})
}

func TestFaultSweepCheckpoints(t *testing.T) {
	t.Parallel()
	sweepOK(t, 120, func(t *testing.T) (*Store, func(context.Context) error, func(context.Context) error) {
		s, _, _ := newStore(t)
		_, _, wSes := worker(t, s)
		return mkSweep(s, func(ctx context.Context) error {
			_, err := s.WriteCheckpoint(ctx, wSes.ID, CheckpointInput{Kind: Accepted, Summary: "starting"})
			return err
		}, nil)
	})
	sweepOK(t, 160, func(t *testing.T) (*Store, func(context.Context) error, func(context.Context) error) {
		s, _, _ := newStore(t)
		_, _, wSes := worker(t, s)
		if _, err := s.WriteCheckpoint(context.Background(), wSes.ID, CheckpointInput{Kind: Accepted, Summary: "starting"}); err != nil {
			t.Fatal(err)
		}
		return mkSweep(s, func(ctx context.Context) error {
			_, err := s.WriteCheckpoint(ctx, wSes.ID, CheckpointInput{Kind: CompletedCkp, Summary: "done",
				Verification: []Verify{{Cmd: "go test ./...", Phase: "green", OK: true}}})
			return err
		}, nil)
	})
}

func TestFaultSweepQueuedRetryOperation(t *testing.T) {
	t.Parallel()
	// Retry while the predecessor is still stopping queues a durable intent.
	sweepOK(t, 120, func(t *testing.T) (*Store, func(context.Context) error, func(context.Context) error) {
		s, _, _ := newStore(t)
		orch, w, wSes := worker(t, s)
		orchSes, _ := s.LatestSession(context.Background(), orch.ID)
		if err := s.SetSessionState(context.Background(), wSes.ID, Stopping); err != nil {
			t.Fatal(err)
		}
		return mkSweep(s, func(ctx context.Context) error {
			_, err := s.Retry(ctx, w.Name, "queued", orchSes.ID, "r1")
			return err
		}, func() error {
			// The intent is one operation or none, never a duplicate.
			var n int
			if err := s.DB.QueryRow(`SELECT COUNT(*) FROM agent_operations WHERE agent_id = ?`, w.ID).Scan(&n); err != nil {
				return err
			}
			if n > 1 {
				return fmt.Errorf("operations = %d, want at most 1", n)
			}
			return nil
		})
	})
	// ResumeOperations then drives that intent to a successor launch.
	sweepOK(t, 250, func(t *testing.T) (*Store, func(context.Context) error, func(context.Context) error) {
		s, tm, _ := newStore(t)
		orch, w, wSes := worker(t, s)
		orchSes, _ := s.LatestSession(context.Background(), orch.ID)
		ctx := context.Background()
		if err := s.SetSessionState(ctx, wSes.ID, Stopping); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Retry(ctx, w.Name, "queued", orchSes.ID, "r1"); err != nil {
			t.Fatal(err)
		}
		if err := s.SetSessionState(ctx, wSes.ID, Crashed); err != nil {
			t.Fatal(err)
		}
		panes(tm)
		return mkSweep(s, s.ResumeOperations, func() error {
			// However far the launch got, an agent never has two live sessions.
			return wantCount(s, `SELECT CASE WHEN COUNT(*) > 1 THEN 1 ELSE 0 END FROM sessions
				WHERE agent_id = ? AND state IN ('spawning', 'running')`, 0, w.ID)
		})
	})
}

func TestFaultSweepReconcileAndPauseAll(t *testing.T) {
	t.Parallel()
	// Reconcile over a worker whose pane has vanished: the session is judged dead.
	sweepOK(t, 300, func(t *testing.T) (*Store, func(context.Context) error, func(context.Context) error) {
		s, tm, _ := newStore(t)
		_, w, wSes := worker(t, s)
		if _, err := s.WriteCheckpoint(context.Background(), wSes.ID, CheckpointInput{Kind: Accepted, Summary: "starting"}); err != nil {
			t.Fatal(err)
		}
		panes(tm)
		return mkSweep(s, s.Reconcile, func() error {
			// However far reconcile got, the agent never ends with two live sessions.
			return wantCount(s, `SELECT CASE WHEN COUNT(*) > 1 THEN 1 ELSE 0 END FROM sessions
				WHERE agent_id = ? AND state IN ('spawning', 'running')`, 0, w.ID)
		})
	})
	sweepOK(t, 200, func(t *testing.T) (*Store, func(context.Context) error, func(context.Context) error) {
		s, _, _ := newStore(t)
		_, w, _ := worker(t, s)
		return mkSweep(s, func(ctx context.Context) error {
			_, err := s.PauseAll(ctx)
			return err
		}, func() error {
			return wantCount(s, `SELECT COUNT(*) FROM sessions se WHERE se.agent_id = ? AND se.state = 'pause_requested'
				AND NOT EXISTS (SELECT 1 FROM messages m WHERE m.to_agent_id = se.agent_id AND m.kind = 'control')`, 0, w.ID)
		})
	})
}

// buildRunsOf counts a workflow's runs of one step: a recovered start must
// leave exactly one build run, never a duplicate and never none.
func buildRunsOf(s *Store, workflowID string) (int, error) {
	var n int
	err := s.DB.QueryRow(`SELECT COUNT(*) FROM workflow_runs WHERE workflow_id = ? AND step_id = 'build'`, workflowID).Scan(&n)
	return n, err
}

// workflowIDs lists every workflow row, so an invariant can check the one a
// faulted start may have committed.
func workflowIDs(s *Store) ([]string, error) {
	rows, err := s.DB.Query(`SELECT id FROM workflows`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// A start that committed its workflow row is recoverable: the next advance
// (what the stall scan runs) gives it exactly one build run.
func startedWorkflowRecovers(s *Store) func() error {
	return func() error {
		wfs, err := workflowIDs(s)
		if err != nil {
			return err
		}
		if len(wfs) > 1 {
			return fmt.Errorf("workflows = %v, want at most one", wfs)
		}
		for _, id := range wfs {
			if err := s.advance(context.Background(), id); err != nil {
				return fmt.Errorf("recovering advance: %w", err)
			}
			if n, err := buildRunsOf(s, id); err != nil || n != 1 {
				return fmt.Errorf("build runs after recovery = %d (err %v), want 1", n, err)
			}
		}
		return nil
	}
}

func TestFaultSweepStartWorkflow(t *testing.T) {
	t.Parallel()
	sweepReads(t, 250, func(t *testing.T) (*Store, func(context.Context) error, func(context.Context) error) {
		s, _, _ := newStore(t)
		orch, taskKey := seedWorkflowTask(t, s, buildReviewSpec(t))
		wtID, _, _, _ := seedOwnedRepoWorktree(t, s, orch)
		return mkSweep(s, func(ctx context.Context) error {
			_, err := s.StartWorkflow(ctx, orch, StartWorkflowInput{ItemKey: taskKey,
				Worktrees: []WorkflowWorktree{{WorktreeID: wtID, Mode: "rw"}}})
			return err
		}, startedWorkflowRecovers(s))
	})
}

// advance is swept directly: through StartWorkflow and WriteCheckpoint its
// errors are logged, not returned. The first case is the crash window a
// committed start documents: the workflows row exists and advance never ran.
func TestFaultSweepAdvance(t *testing.T) {
	t.Parallel()
	sweepReads(t, 250, func(t *testing.T) (*Store, func(context.Context) error, func(context.Context) error) {
		s, _, _ := newStore(t)
		orch, taskKey := seedWorkflowTask(t, s, buildReviewSpec(t))
		wtID, _, _, _ := seedOwnedRepoWorktree(t, s, orch)
		it, err := s.Items.Get(context.Background(), taskKey)
		if err != nil {
			t.Fatal(err)
		}
		wts, _ := json.Marshal([]WorkflowWorktree{{WorktreeID: wtID, Mode: "rw"}})
		wfID := ids.New("wf")
		if _, err := s.DB.ExecContext(context.Background(), `INSERT INTO workflows
			(id, item_id, root_item_id, owner_agent_id, state, round, extra_rounds, context_json, worktrees_json, created_at, updated_at)
			VALUES (?, ?, ?, ?, 'running', 1, 0, '[]', ?, 1, 1)`, wfID, it.ID, it.RootID, orch.ID, string(wts)); err != nil {
			t.Fatal(err)
		}
		return mkSweep(s, func(ctx context.Context) error { return s.advance(ctx, wfID) }, startedWorkflowRecovers(s))
	})
	// A workflow already in flight: advance finds its active build run and waits.
	sweepReads(t, 250, func(t *testing.T) (*Store, func(context.Context) error, func(context.Context) error) {
		s, _, _, st, _ := startedSweepWorkflow(t)
		return mkSweep(s, func(ctx context.Context) error { return s.advance(ctx, st.ID) }, startedWorkflowRecovers(s))
	})
}

// startedSweepWorkflow is a store with a gated build/review workflow started
// and its build agent running.
func startedSweepWorkflow(t *testing.T) (s *Store, orch Agent, taskKey string, st WorkflowState, head string) {
	t.Helper()
	s, _, _ = newStore(t)
	orch, taskKey, _, st, head = startedWorkflow(t, s, gatedBuildReviewSpec(t, 1))
	return s, orch, taskKey, st, head
}

func TestFaultSweepResumeWorkflow(t *testing.T) {
	t.Parallel()
	sweepReads(t, 300, func(t *testing.T) (*Store, func(context.Context) error, func(context.Context) error) {
		s, orch, taskKey, st, head := startedSweepWorkflow(t)
		escalateViaRoundsExhausted(t, s, orch, taskKey, st.ID, head)
		return mkSweep(s, func(ctx context.Context) error {
			_, err := s.ResumeWorkflow(ctx, orch, ResumeWorkflowInput{ItemKey: taskKey, Decision: "retry", Note: "again"})
			return err
		}, func() error {
			// A resume either left the workflow escalated or running; never lost.
			return wantCount(s, `SELECT COUNT(*) FROM workflows WHERE id = ? AND state IN ('escalated', 'running')`, 1, st.ID)
		})
	})
}

// A story's workflow needs a worktree the caller owns (read-only is enough),
// a different ownership check from a task's.
func TestFaultSweepStartStoryWorkflow(t *testing.T) {
	t.Parallel()
	sweepReads(t, 250, func(t *testing.T) (*Store, func(context.Context) error, func(context.Context) error) {
		s, _, _ := newStore(t)
		orch, _ := seedWorkflowTask(t, s, buildReviewSpec(t))
		setItemWorkflow(t, s, "STORY-1", workflow.Spec{AfterTasks: &workflow.Step{ID: "story-review", Review: []string{"reviewer"}}})
		wtID, _, _, _ := seedOwnedRepoWorktree(t, s, orch)
		return mkSweep(s, func(ctx context.Context) error {
			_, err := s.StartWorkflow(ctx, orch, StartWorkflowInput{ItemKey: "STORY-1",
				Worktrees: []WorkflowWorktree{{WorktreeID: wtID, Mode: "ro"}}})
			return err
		}, func() error {
			wfs, err := workflowIDs(s)
			if err != nil || len(wfs) > 1 {
				return fmt.Errorf("workflows = %v (err %v), want at most one", wfs, err)
			}
			return nil
		})
	})
}

// StepForAgent and ResolveAnsweredInTerminal answer or close on a read: a
// failed read must reach the caller, not look like "no step" or "nothing open".
func TestFaultSweepReadsReachTheCaller(t *testing.T) {
	t.Parallel()
	sweepReads(t, 10, func(t *testing.T) (*Store, func(context.Context) error, func(context.Context) error) {
		s, _, _ := newStore(t)
		_, _, wSes := worker(t, s)
		return mkSweep(s, func(ctx context.Context) error {
			_, _, err := s.StepForAgent(ctx, wSes.AgentID)
			return err
		}, nil)
	})
	sweepReads(t, 30, func(t *testing.T) (*Store, func(context.Context) error, func(context.Context) error) {
		s, _, _ := newStore(t)
		a, ses := spikeSession(t, s, "Terminal answers")
		if _, err := s.Ask(context.Background(), ses.ID, AskInput{Kind: "question", Prompt: "Keep the email?"}); err != nil {
			t.Fatal(err)
		}
		return mkSweep(s, func(ctx context.Context) error { return s.ResolveAnsweredInTerminal(ctx, a.ID) }, nil)
	})
}
