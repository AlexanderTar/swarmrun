package runtime

import (
	"context"
	goruntime "runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/install"
)

// buildReadyToComplete starts a build-then-review workflow and returns the
// coder's session and the completed checkpoint that hands the work to review.
func buildReadyToComplete(t *testing.T, s *Store) (st WorkflowState, coder Session, done CheckpointInput) {
	t.Helper()
	// No launch keeps plugins.lock past its start, so a test can take it as the update.
	s.PluginsAfter = func(_ time.Duration, release func()) func() { release(); return func() {} }
	orch, taskKey := seedWorkflowTask(t, s, gatedBuildReviewSpec(t, 3))
	wtID, _, _, head := seedOwnedRepoWorktree(t, s, orch)
	st, err := s.StartWorkflow(t.Context(), orch, StartWorkflowInput{ItemKey: taskKey,
		Worktrees: []WorkflowWorktree{{WorktreeID: wtID, Mode: "rw"}}})
	if err != nil {
		t.Fatal(err)
	}
	return st, agentSessionForStep(t, s, st.ID, "build"), CheckpointInput{Kind: CompletedCkp, Summary: "done",
		Git: []GitRef{{Repo: "proj", Branch: "main", SHA: head}}}
}

// reviewAgents counts the reviewer agents ever created.
func reviewAgents(t *testing.T, s *Store) int {
	t.Helper()
	var n int
	if err := s.DB.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM agents WHERE role = 'reviewer'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// BUG-237: starting the next step's agent can wait minutes on a running plugin
// update, and the MCP client gives up after 60 s. The checkpoint's reply must
// not wait for it, and neither may the reconcile tick's stall scan.
func TestCompletedCheckpointRepliesWhileTheNextLaunchIsBlocked(t *testing.T) {
	t.Parallel()
	s, tm, clk := clockStore(t)
	st, coder, done := buildReadyToComplete(t, s)
	startedBefore := len(tm.started)

	endUpdate, err := install.TryLockPlugins(s.Home)
	if err != nil {
		t.Fatal(err)
	}
	launching, updateOver := make(chan struct{}), make(chan struct{})
	finishUpdate := sync.OnceFunc(func() { close(updateOver) })
	var waits atomic.Int32
	s.PluginsWait = func(context.Context, time.Duration) bool {
		if waits.Add(1) == 1 {
			close(launching)
			<-updateOver
			endUpdate()
		}
		return true
	}
	var wg sync.WaitGroup
	var background atomic.Bool
	s.Go = func(f func()) { // the first background job really is one; what it starts runs inline, as in newStore
		if background.CompareAndSwap(false, true) {
			wg.Go(f)
			return
		}
		f()
	}
	t.Cleanup(func() { finishUpdate(); wg.Wait() })

	ctx := t.Context()
	replied := make(chan error, 1)
	wg.Go(func() { _, err := s.WriteCheckpoint(ctx, coder.ID, done); replied <- err })
	<-launching
	select {
	case err := <-replied:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the checkpoint did not reply while the reviewer's launch waited for a plugin update")
	}

	// The launch is still waiting: a reconcile tick 31 s later neither waits
	// for it nor starts a second reviewer.
	clk.Advance(stallThreshold + time.Second)
	scanned := make(chan error, 1)
	wg.Go(func() { scanned <- s.recoverWorkflows(ctx) })
	select {
	case err := <-scanned:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the stall scan waited for a launch that is already under way")
	}

	// Shutdown waits for the launch, so the database does not close under it.
	drained := make(chan struct{})
	wg.Go(func() { s.WaitAdvances(); close(drained) })
	select {
	case <-drained:
		t.Fatal("WaitAdvances returned while a launch was still under way")
	case <-time.After(50 * time.Millisecond):
	}

	finishUpdate()
	wg.Wait()
	if n := reviewAgents(t, s); n != 1 {
		t.Fatalf("%d reviewers were created, want 1", n)
	}
	if n := len(tm.started) - startedBefore; n != 1 {
		t.Fatalf("%d panes were started after the checkpoint, want 1: %v", n, tm.started[startedBefore:])
	}
	if ses := agentSessionForStep(t, s, st.ID, "review"); !ses.State.Live() {
		t.Fatalf("reviewer session = %s, want live", ses.State)
	}
}

// BUG-237: once the checkpoint has replied, the daemon can die before the
// workflow advanced, or in the middle of the next agent's launch. After the
// restart the reconcile tick advances it, and only one reviewer ever runs.
func TestWorkflowAdvancesOnceAfterADaemonRestart(t *testing.T) {
	t.Parallel()
	for name, die := range map[string]func(t *testing.T, s *Store){
		"before the advance ran": func(t *testing.T, s *Store) {
			s.Go = func(func()) {}
		},
		"while the launch waited for a plugin update": func(t *testing.T, s *Store) {
			endUpdate, err := install.TryLockPlugins(s.Home)
			if err != nil {
				t.Fatal(err)
			}
			s.PluginsWait = func(context.Context, time.Duration) bool {
				endUpdate()
				goruntime.Goexit() // the daemon is gone: nothing after this line of the launch runs
				return false
			}
			s.Go = func(f func()) {
				var wg sync.WaitGroup
				wg.Go(f)
				wg.Wait()
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, tm, clk := clockStore(t)
			st, coder, done := buildReadyToComplete(t, s)
			inline := s.Go
			startedBefore := len(tm.started)
			die(t, s)
			if _, err := s.WriteCheckpoint(t.Context(), coder.ID, done); err != nil {
				t.Fatal(err)
			}
			if n := len(tm.started) - startedBefore; n != 0 {
				t.Fatalf("%d panes started before the restart, want 0", n)
			}

			s.Go, s.PluginsWait = inline, nil // the restarted daemon
			for range 6 {
				clk.Advance(stallThreshold + time.Second)
				var alive []Pane
				for _, line := range tm.started {
					pane, _, _ := strings.Cut(line, "|")
					alive = append(alive, Pane{Session: pane, Command: "swarm-fake-agent"})
				}
				panes(tm, alive...)
				if err := s.Reconcile(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			if n := len(tm.started) - startedBefore; n != 1 {
				t.Fatalf("%d panes were started for the review, want 1: %v", n, tm.started[startedBefore:])
			}
			if ses := agentSessionForStep(t, s, st.ID, "review"); !ses.State.Live() {
				t.Fatalf("reviewer session = %s, want live", ses.State)
			}
		})
	}
}
