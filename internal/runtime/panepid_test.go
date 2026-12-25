package runtime

import (
	"context"
	"sync"
	"syscall"
	"testing"
	"time"
)

// procTable is a fake process table: which pids are alive, and every signal
// sent to one. It stands in for syscall.Kill (kill -0 probes, group kills).
type procTable struct {
	mu    sync.Mutex
	alive map[int]bool
	sent  map[int][]syscall.Signal
}

func newProcTable(pids ...int) *procTable {
	p := &procTable{alive: map[int]bool{}, sent: map[int][]syscall.Signal{}}
	for _, pid := range pids {
		p.alive[pid] = true
	}
	return p
}

func (p *procTable) set(pid int, alive bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.alive[pid] = alive
}

func (p *procTable) signal(pid int, sig syscall.Signal) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	target := max(pid, -pid) // a negative pid is that process's group
	if sig != 0 {
		p.sent[target] = append(p.sent[target], sig)
	}
	if !p.alive[target] {
		return syscall.ESRCH
	}
	return nil
}

func (p *procTable) signalsTo(pid int) []syscall.Signal {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]syscall.Signal(nil), p.sent[pid]...)
}

// BUG-199: a pane missing from the listing is not a dead session while the
// process the pane ran is still alive; it is crashed only once that process
// is gone.
func TestReconcileCrashesAMissingPaneOnlyAfterItsPidIsGone(t *testing.T) {
	t.Parallel()
	s, tm, at := clockStore(t)
	ctx := context.Background()
	procs := newProcTable(4242)
	s.Signal = procs.signal
	orch, _, wSes := worker(t, s)
	w, _ := s.agentByID(ctx, wSes.AgentID)
	s.WriteCheckpoint(ctx, wSes.ID, CheckpointInput{Kind: Accepted, Summary: "starting"})

	panes(tm, Pane{Session: w.Name, Command: "swarm-fake-agent", Pid: 4242},
		Pane{Session: orch.Name, Command: "swarm-fake-agent", Pid: 4243})
	tm.env[w.Name] = map[string]string{"SWARM_SESSION": wSes.ID}
	tm.env[orch.Name] = map[string]string{"SWARM_SESSION": mustSessionID(t, s, orch.ID)}
	if err := s.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}

	panes(tm) // the listing works, but the pane is not in it
	for range 3 {
		at.Advance(spawnGracePeriod + time.Second)
		if err := s.Reconcile(ctx); err != nil {
			t.Fatal(err)
		}
		if ses, _ := s.LatestSession(ctx, w.ID); ses.State == Crashed {
			t.Fatal("session marked crashed while the pid its pane ran (4242) is still alive")
		}
	}

	procs.set(4242, false)
	if err := s.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if ses, _ := s.LatestSession(ctx, w.ID); ses.State != Crashed {
		t.Fatalf("session is %s after its pane pid exited and its pane stayed missing, want crashed", ses.State)
	}
}

// With the tmux server unreachable (no listing at all), a session whose
// recorded process is gone really did die and is resolved; one whose process
// is alive, or one with no recorded pid, is left alone.
func TestReconcileResolvesOnlyDeadPidsWhileTmuxIsUnreachable(t *testing.T) {
	t.Parallel()
	s, tm, at := clockStore(t)
	ctx := context.Background()
	procs := newProcTable(5001, 5002)
	s.Signal = procs.signal
	orch, _, wSes := worker(t, s)
	w, _ := s.agentByID(ctx, wSes.AgentID)
	s.WriteCheckpoint(ctx, wSes.ID, CheckpointInput{Kind: Accepted, Summary: "starting"})

	panes(tm, Pane{Session: w.Name, Command: "swarm-fake-agent", Pid: 5001},
		Pane{Session: orch.Name, Command: "swarm-fake-agent", Pid: 5002})
	tm.env[w.Name] = map[string]string{"SWARM_SESSION": wSes.ID}
	tm.env[orch.Name] = map[string]string{"SWARM_SESSION": mustSessionID(t, s, orch.ID)}
	if err := s.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}

	s.Tmux = &erroringTmux{fakeTmux: tm, panesErr: ErrNoServer}
	procs.set(5001, false) // the worker's process died; the orchestrator's did not
	for range 3 {
		at.Advance(spawnGracePeriod + time.Second)
		if err := s.Reconcile(ctx); err != nil {
			t.Fatalf("Reconcile with the tmux server unreachable: %v", err)
		}
	}
	if ses, _ := s.LatestSession(ctx, w.ID); ses.State != Crashed {
		t.Fatalf("worker is %s, want crashed: its process is gone and tmux cannot say otherwise", ses.State)
	}
	if ses, _ := s.LatestSession(ctx, orch.ID); ses.State == Crashed {
		t.Fatal("orchestrator marked crashed while its process (5002) is alive")
	}
}

// A previous generation's pane can survive on a tmux server the daemon no
// longer reaches, so the kill by name before a new start never touches it
// (BUG-199: the old process kept committing next to its replacement). The
// recorded pid's process group is signalled too, but only when the process
// still looks like that agent's.
func TestStartSessionEndsAStalePanesProcessGroup(t *testing.T) {
	t.Parallel()
	s, tm, _ := clockStore(t)
	ctx := context.Background()
	procs := newProcTable(777, 778)
	s.Signal = procs.signal
	_, _, wSes := worker(t, s)
	w, _ := s.agentByID(ctx, wSes.AgentID)

	panes(tm, Pane{Session: w.Name, Command: "swarm-fake-agent", Pid: 777})
	tm.env[w.Name] = map[string]string{"SWARM_SESSION": wSes.ID}
	if err := s.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	// The session is resolved crashed, but its process lives on (it is on a
	// server the daemon cannot reach); pid 778 is some other process.
	mustExec(t, s.DB, `UPDATE sessions SET state = 'crashed', ended_at = 1 WHERE id = ?`, wSes.ID)
	s.Procs = func() ([]OSProc, error) {
		return []OSProc{{PID: 777, Args: "claude -n " + w.Name + " --session-id x"}, {PID: 778, Args: "vim notes.txt"}}, nil
	}
	if _, err := s.startSession(ctx, w, wSes.Attempt, wSes.Generation+1, false, "", ""); err != nil {
		t.Fatal(err)
	}
	if got := procs.signalsTo(777); len(got) == 0 {
		t.Fatal("the stale pane's process group (pid 777, still running as this agent) was never signalled")
	}
	if got := procs.signalsTo(778); len(got) != 0 {
		t.Fatalf("an unrelated process (pid 778) was signalled: %v", got)
	}
}
