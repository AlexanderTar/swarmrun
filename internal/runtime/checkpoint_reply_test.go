package runtime

import (
	"context"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/install"
	"github.com/AlexanderTar/swarmrun/internal/items"
	"github.com/AlexanderTar/swarmrun/internal/workflow"
)

// buildReadyToComplete starts a build-then-review workflow and returns the
// coder's session and the completed checkpoint that hands the work to review.
func buildReadyToComplete(t *testing.T, s *Store, reviewers ...string) (st WorkflowState, coder Session, done CheckpointInput) {
	t.Helper()
	// No launch keeps plugins.lock past its start, so a test can take it as the update.
	s.PluginsAfter = func(_ time.Duration, release func()) func() { release(); return func() {} }
	spec, err := workflow.Resolve(workflow.Spec{Steps: []workflow.Step{
		{ID: "build", Run: "coder", Gates: []workflow.Gate{workflow.GateCommit}},
		{ID: "review", Review: reviewers, Of: "build",
			Loop: &workflow.Loop{Fix: "build", MaxRounds: 3, OnExhausted: "escalate"}},
	}}, false)
	if err != nil {
		t.Fatal(err)
	}
	orch, taskKey := seedWorkflowTask(t, s, spec)
	wtID, _, _, head := seedOwnedRepoWorktree(t, s, orch)
	st, err = s.StartWorkflow(t.Context(), orch, StartWorkflowInput{ItemKey: taskKey,
		Worktrees: []WorkflowWorktree{{WorktreeID: wtID, Mode: "rw"}}})
	if err != nil {
		t.Fatal(err)
	}
	return st, agentSessionForStep(t, s, st.ID, "build"), CheckpointInput{Kind: CompletedCkp, Summary: "done",
		Git: []GitRef{{Repo: "proj", Branch: "main", SHA: head}}}
}

// roleSessions counts the sessions ever created for role's agents.
func roleSessions(t *testing.T, s *Store, role string) int {
	t.Helper()
	var n int
	if err := s.DB.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM sessions
		WHERE agent_id IN (SELECT id FROM agents WHERE role = ?)`, role).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// roleAgent is the one agent with role: its workflow run is not linked to it
// until its launch is over.
func roleAgent(t *testing.T, s *Store, role string) Agent {
	t.Helper()
	ids, err := s.queryIDs(t.Context(), `SELECT id FROM agents WHERE role = ?`, role)
	if err != nil || len(ids) != 1 {
		t.Fatalf("agents with role %s = %v, %v; want one", role, ids, err)
	}
	a, err := s.agentByID(t.Context(), ids[0])
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// blockedLaunch is a workflow whose coder has completed and whose last reviewer
// is waiting to launch behind a plugin update.
type blockedLaunch struct {
	s       *Store
	tm      *fakeTmux
	clk     *testClock
	st      WorkflowState
	release func() // ends the update and waits for everything it held up
}

// blockLastLaunch completes the build and returns once the last of reviewers is
// waiting to launch. The checkpoint must have replied by then.
func blockLastLaunch(t *testing.T, reviewers ...string) blockedLaunch {
	t.Helper()
	s, tm, clk := clockStore(t)
	st, coder, done := buildReadyToComplete(t, s, reviewers...)

	var endUpdate func()
	startUpdate := func() {
		var err error
		if endUpdate, err = install.TryLockPlugins(s.Home); err != nil {
			t.Error(err)
		}
	}
	launching, updateOver := make(chan struct{}), make(chan struct{})
	waiting := sync.OnceFunc(func() { close(launching) })
	unlock := sync.OnceFunc(func() { endUpdate() })
	s.PluginsWait = func(context.Context, time.Duration) bool { // a second waiter is what a failing test would show
		waiting()
		<-updateOver
		unlock()
		return true
	}
	var launched atomic.Int64 // the held launches end side by side
	s.PluginsAfter = func(_ time.Duration, release func()) func() {
		release()
		if launched.Add(1) == int64(len(reviewers)-1) {
			startUpdate()
		}
		return func() {}
	}
	if len(reviewers) == 1 {
		startUpdate()
	}

	var wg sync.WaitGroup
	var over atomic.Bool
	var first sync.Once
	s.Go = func(f func()) { // a real background job while the launch waits; inline before and after, as in newStore
		background := false
		first.Do(func() { background = true })
		select {
		case <-launching:
			background = !over.Load()
		default:
		}
		if background {
			wg.Go(f)
			return
		}
		f()
	}
	finish := sync.OnceFunc(func() { over.Store(true); close(updateOver) })
	b := blockedLaunch{s: s, tm: tm, clk: clk, st: st, release: func() { finish(); wg.Wait() }}
	t.Cleanup(b.release)

	ctx := t.Context()
	replied := make(chan error, 1)
	wg.Go(func() { _, err := s.WriteCheckpoint(ctx, coder.ID, done); replied <- err })
	select {
	case <-launching:
	case <-time.After(20 * time.Second):
		t.Fatal("no launch waited for the plugin update")
	}
	select {
	case err := <-replied:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the checkpoint did not reply while the reviewer's launch waited for a plugin update")
	}
	return b
}

// tick runs one whole reconcile tick d later, with a live pane for every agent
// started so far except dead, and fails when the tick does not return.
func (b blockedLaunch) tick(t *testing.T, d time.Duration, dead ...string) {
	t.Helper()
	b.clk.Advance(d)
	var alive []Pane
	for _, line := range b.tm.started {
		if pane, _, _ := strings.Cut(line, "|"); !slices.Contains(dead, pane) {
			alive = append(alive, Pane{Session: pane, Command: "swarm-fake-agent"})
		}
	}
	panes(b.tm, alive...)
	ctx, returned := t.Context(), make(chan error, 1)
	go func() { returned <- b.s.Reconcile(ctx) }()
	select {
	case err := <-returned:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the reconcile tick waited for a launch that waits for a plugin update")
	}
}

// BUG-237: starting the next step's agent can wait minutes on a running plugin
// update, and the MCP client gives up after 60 s. Neither the checkpoint's reply
// nor the reconcile tick may wait for it, and the waiting agent, which has no
// pane yet, must not be taken for a crashed one and started a second time.
func TestCompletedCheckpointRepliesWhileTheNextLaunchIsBlocked(t *testing.T) {
	t.Parallel()
	b := blockLastLaunch(t, "reviewer")
	startedBefore := len(b.tm.started)
	for range 6 { // well past spawnGracePeriod, which a missing pane gets twice
		b.tick(t, 5*time.Second)
	}
	b.tick(t, stallThreshold+time.Second)
	if ses, err := b.s.LatestSession(t.Context(), roleAgent(t, b.s, "reviewer").ID); err != nil || ses.State != Spawning {
		t.Fatalf("the waiting reviewer's session = %s, %v; want spawning", ses.State, err)
	}

	// Shutdown waits for the launch, so the database does not close under it.
	drained := make(chan struct{})
	go func() { b.s.WaitAdvances(); close(drained) }()
	select {
	case <-drained:
		t.Fatal("WaitAdvances returned while a launch was still under way")
	case <-time.After(50 * time.Millisecond):
	}

	b.release()
	select {
	case <-drained:
	case <-time.After(10 * time.Second):
		t.Fatal("WaitAdvances did not return after the launch")
	}
	for range 6 {
		b.tick(t, 5*time.Second)
	}
	b.tick(t, stallThreshold+time.Second)
	if n := roleSessions(t, b.s, "reviewer"); n != 1 {
		t.Fatalf("%d reviewer sessions were created, want 1", n)
	}
	if n := len(b.tm.started) - startedBefore; n != 1 {
		t.Fatalf("%d panes were started after the checkpoint, want 1: %v", n, b.tm.started[startedBefore:])
	}
	if ses := agentSessionForStep(t, b.s, b.st.ID, "review"); !ses.State.Live() {
		t.Fatalf("reviewer session = %s, want live", ses.State)
	}
}

// A reviewer that dies while the other one waits to launch is still retried,
// but the tick that notices it does not wait for the launch.
func TestReconcileRetriesADeadReviewerWithoutWaitingForABlockedLaunch(t *testing.T) {
	t.Parallel()
	b := blockLastLaunch(t, "reviewer", "ui_reviewer")
	dead := roleAgent(t, b.s, "reviewer")
	for range 6 {
		b.tick(t, 5*time.Second, dead.Name)
	}
	// The retry does not wait for the other launch either.
	if states, err := b.s.queryIDs(t.Context(), `SELECT state FROM sessions WHERE agent_id = ? ORDER BY generation`, dead.ID); err != nil ||
		!slices.Equal(states, []string{"crashed", "spawning"}) {
		t.Fatalf("the dead reviewer's sessions = %v, %v; want crashed, then spawning", states, err)
	}

	b.release()
	for range 3 {
		b.tick(t, 5*time.Second)
	}
	for role, want := range map[string]int{"reviewer": 2, "ui_reviewer": 1} {
		if n := roleSessions(t, b.s, role); n != want {
			t.Errorf("%d %s sessions were created, want %d", n, role, want)
		}
		if ses, err := b.s.LatestSession(t.Context(), roleAgent(t, b.s, role).ID); err != nil || !ses.State.Live() {
			t.Errorf("%s session = %s, %v; want live", role, ses.State, err)
		}
	}
}

// Cancelling the item while the next agent waits to launch does not hold up the
// tick either, and nothing is left running once the launch is over.
func TestReconcileCancelsAWorkflowWithoutWaitingForABlockedLaunch(t *testing.T) {
	t.Parallel()
	b := blockLastLaunch(t, "reviewer")
	started := len(b.tm.started)
	if _, err := b.s.Items.Transition(t.Context(), "TASK-1", items.Cancelled, items.User("board")); err != nil {
		t.Fatal(err)
	}
	b.tick(t, 5*time.Second)
	b.release()
	b.tick(t, 5*time.Second)
	if got := workflowStateOf(t, b.s, b.st.ID); got != "cancelled" {
		t.Fatalf("workflow = %s, want cancelled", got)
	}
	reviewer := roleAgent(t, b.s, "reviewer")
	ses, err := b.s.LatestSession(t.Context(), reviewer.ID)
	if err != nil || ses.State.Live() {
		t.Fatalf("reviewer session = %s, %v; want ended", ses.State, err)
	}
	b.tick(t, 5*time.Second)
	if n := len(b.tm.started) - started; n != 0 {
		t.Fatalf("%d panes were started for the cancelled workflow: %v", n, b.tm.started[started:])
	}
}

// Pausing an agent that waits to launch: there is no pane to interrupt until the
// launch is over, and real tmux fails on a missing one, which ends the tick.
func TestPauseSendsNoKeysToAnAgentWaitingToLaunch(t *testing.T) {
	t.Parallel()
	b := blockLastLaunch(t, "reviewer")
	reviewer := roleAgent(t, b.s, "reviewer")
	if _, err := b.s.Pause(t.Context(), reviewer.Name, "session"); err != nil {
		t.Fatal(err)
	}
	b.tick(t, time.Hour) // past any pause deadline
	if len(b.tm.keys) != 0 {
		t.Fatalf("keys sent while no pane exists: %v", b.tm.keys)
	}
	b.release()
	b.tick(t, time.Second)
	if len(b.tm.keys) != 1 || !strings.HasPrefix(b.tm.keys[0], reviewer.Name+"|") {
		t.Fatalf("keys = %v, want the overdue pause to interrupt %s once it runs", b.tm.keys, reviewer.Name)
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
			st, coder, done := buildReadyToComplete(t, s, "reviewer")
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
			b := blockedLaunch{s: s, tm: tm, clk: clk}
			for range 6 {
				b.tick(t, stallThreshold+time.Second)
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
