package runtime

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/install"
)

// launchWaitStore is a store whose launches never keep plugins.lock, with a
// worker that has reported in.
func launchWaitStore(t *testing.T) (s *Store, b blockedLaunch, orch, w Agent) {
	t.Helper()
	s, tm, clk := clockStore(t)
	s.PluginsAfter = func(_ time.Duration, release func()) func() { release(); return func() {} }
	orch, w, ses := worker(t, s)
	if _, err := s.WriteCheckpoint(t.Context(), ses.ID, CheckpointInput{Kind: Accepted, Summary: "starting"}); err != nil {
		t.Fatal(err)
	}
	return s, blockedLaunch{s: s, tm: tm, clk: clk}, orch, w
}

// startPluginUpdate makes every launch from here on wait until b.release.
// waiting closes once one does; the daemon's background jobs are real meanwhile.
func startPluginUpdate(t *testing.T, b *blockedLaunch) (waiting <-chan struct{}) {
	t.Helper()
	end, err := install.TryLockPlugins(b.s.Home)
	if err != nil {
		t.Fatal(err)
	}
	blocked, over := make(chan struct{}), make(chan struct{})
	first := sync.OnceFunc(func() { close(blocked) })
	unlock := sync.OnceFunc(func() { end() })
	b.s.PluginsWait = func(context.Context, time.Duration) bool { first(); <-over; unlock(); return true }
	var wg sync.WaitGroup
	b.s.Go = func(f func()) {
		select {
		case <-over:
			f()
		default:
			wg.Go(f)
		}
	}
	finish := sync.OnceFunc(func() { close(over) })
	b.release = func() { finish(); wg.Wait(); unlock() }
	t.Cleanup(b.release)
	return blocked
}

func waitFor(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(20 * time.Second):
		t.Fatalf("timed out: %s", what)
	}
}

func noAckRelays(t *testing.T, s *Store, parentID string) int {
	t.Helper()
	var n int
	if err := s.DB.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM messages WHERE to_agent_id = ?
		AND payload_json LIKE '%"event":"no_ack"%'`, parentID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// BUG-287: a spawned agent whose launch waits for a plugin update has no pane
// yet and is not crashed. Its two minutes to report in start when the launch
// ends, not when it was asked for, and a silent agent is still reported then,
// also by a daemon that restarted in between.
func TestSpawnWaitingForAPluginUpdateIsNeitherCrashedNorSilent(t *testing.T) {
	t.Parallel()
	for _, restart := range []bool{false, true} {
		s, b, orch, _ := launchWaitStore(t)
		started := len(b.tm.started)
		waiting := startPluginUpdate(t, &b)
		ctx, spawned := t.Context(), make(chan error, 1)
		go func() {
			_, _, err := s.Spawn(ctx, SpawnInput{ItemKey: "TASK-1", Role: RoleReviewer, Kind: Fake, Model: "fake-1",
				ParentAgentID: orch.ID, Brief: BriefInput{Objective: "review it"}})
			spawned <- err
		}()
		waitFor(t, waiting, "no launch waited for the plugin update")
		id := roleAgent(t, s, "reviewer").ID
		for range 36 { // three minutes: past the crash grace and the ack timeout
			b.tick(t, 5*time.Second)
		}
		if ses, err := s.LatestSession(ctx, id); err != nil || ses.State != Spawning {
			t.Fatalf("session while the launch waits = %s, %v; want spawning", ses.State, err)
		}
		b.release()
		if err := <-spawned; err != nil {
			t.Fatal(err)
		}
		if restart {
			b.s = &Store{DB: s.DB, Events: s.Events, Items: s.Items, Settings: s.Settings, Catalog: s.Catalog, Home: s.Home,
				Now: s.Now, Log: s.Log, Tmux: s.Tmux, Worktree: s.Worktree, Notify: s.Notify, Adapters: s.Adapters,
				CloneRoot: s.CloneRoot, OpenPaths: s.OpenPaths, Procs: s.Procs, After: s.After, Go: s.Go}
		}
		b.tick(t, ackTimeout-5*time.Second)
		if ses, err := s.LatestSession(ctx, id); err != nil || !ses.State.Live() || roleSessions(t, s, "reviewer") != 1 || len(b.tm.started) != started+1 {
			t.Fatalf("restart=%v: after the launch session = %s, %v, panes = %v; want one live agent", restart, ses.State, err, b.tm.started[started:])
		}
		if n := noAckRelays(t, s, orch.ID); n != 0 {
			t.Fatalf("restart=%v: %d no_ack relays within two minutes of the launch, want 0", restart, n)
		}
		b.tick(t, 10*time.Second)
		if n := noAckRelays(t, s, orch.ID); n != 1 {
			t.Fatalf("restart=%v: %d no_ack relays for an agent silent for two minutes, want 1", restart, n)
		}
	}
}

// A handoff asked for while the agent's launch still waits must not take the
// missing pane for a dead predecessor: the launch would start its pane beside
// the successor's, under the same tmux name. It waits for the launch, lets the
// agent save its work, and only then replaces it.
func TestHandoffWaitsForAnAgentThatIsStillLaunching(t *testing.T) {
	t.Parallel()
	for _, mode := range []ReplacementMode{ModeHandoff, ModeRecover} {
		s, b, orch, _ := launchWaitStore(t)
		started := len(b.tm.started)
		waiting := startPluginUpdate(t, &b)
		ctx, spawned := t.Context(), make(chan error, 1)
		go func() {
			_, _, err := s.Spawn(ctx, SpawnInput{ItemKey: "TASK-1", Role: RoleReviewer, Kind: Fake, Model: "fake-1",
				ParentAgentID: orch.ID, Brief: BriefInput{Objective: "review it"}})
			spawned <- err
		}()
		waitFor(t, waiting, "no launch waited for the plugin update")
		reviewer := roleAgent(t, s, "reviewer")
		first := mustSessionID(t, s, reviewer.ID)

		asked := make(chan error, 1)
		go func() {
			_, err := s.RequestReplacement(ctx, reviewer.ID, mode, "replace", "")
			asked <- err
		}()
		select {
		case err := <-asked:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("%s: the request waited for a launch", mode)
		}
		untouched := func() {
			t.Helper()
			if n := roleSessions(t, s, "reviewer"); n != 1 {
				t.Fatalf("%s: %d reviewer sessions while the first one still launches, want 1", mode, n)
			}
			if ses, _ := s.LatestSession(ctx, reviewer.ID); !ses.State.Live() {
				t.Fatalf("%s: the launching session was marked %s", mode, ses.State)
			}
		}
		untouched()
		b.tick(t, time.Hour) // past the pause deadline: there is nothing to stop yet
		untouched()

		b.release()
		if err := <-spawned; err != nil {
			t.Fatal(err)
		}
		if n := len(b.tm.started) - started; n != 1 {
			t.Fatalf("%s: %d panes after the launch, want the first session's only", mode, n)
		}
		b.tm.onKill = func() { b.tm.env[reviewer.Name] = nil } // the pane ends with its kill
		for range 3 {
			b.tick(t, 5*time.Second)
		}
		ses, _ := s.LatestSession(ctx, reviewer.ID)
		if got := b.tm.env[reviewer.Name]["SWARM_SESSION"]; ses.ID == first || !ses.State.Live() || got != ses.ID || len(b.tm.started)-started != 2 {
			t.Fatalf("%s: latest session %s is %s and the pane runs %s; want the live successor of %s", mode, ses.ID, ses.State, got, first)
		}
	}
}
