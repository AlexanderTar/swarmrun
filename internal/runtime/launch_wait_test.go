package runtime

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/attribution"
	"github.com/AlexanderTar/swarmrun/internal/events"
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
// the successor's, under the same tmux name. It waits for the launch and
// only then replaces the agent.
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

// request is one call that starts an agent, with everything it needs prepared.
type request struct {
	orch  Agent
	call  func() error  // sent again with the same request id by a client that gave up waiting
	agent func() Agent  // the agent it starts
	state func() string // the agent's session state in the reply, when the reply has one
}

// launchRequests are the calls that start an agent, each on a fresh store.
var launchRequests = map[string]func(t *testing.T, s *Store, tm *fakeTmux) request{
	"start workflow": func(t *testing.T, s *Store, _ *fakeTmux) request {
		orch, taskKey := seedWorkflowTask(t, s, buildReviewSpec(t))
		wtID, _, _, _ := seedOwnedRepoWorktree(t, s, orch)
		var st WorkflowState
		return request{orch: orch, agent: func() Agent { return roleAgent(t, s, "coder") },
			state: func() string { return st.Runs[0].AgentSessionState },
			call: func() (err error) {
				st, err = s.StartWorkflow(t.Context(), orch, StartWorkflowInput{ItemKey: taskKey, SessionID: "caller", RequestID: "r1",
					Worktrees: []WorkflowWorktree{{WorktreeID: wtID, Mode: "rw"}}})
				return err
			}}
	},
	"resume workflow": func(t *testing.T, s *Store, tm *fakeTmux) request {
		started, _, _ := buildReadyToComplete(t, s, "reviewer")
		first := roleAgent(t, s, "coder")
		orch, err := s.agentByID(t.Context(), first.ParentAgentID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Cancel(t.Context(), first.Name, "", ""); err != nil {
			t.Fatal(err)
		}
		if got := workflowStateOf(t, s, started.ID); got != "escalated" {
			t.Fatalf("setup: workflow = %s, want escalated", got)
		}
		var st WorkflowState
		return request{orch: orch, agent: func() Agent {
			a, err := s.agentByID(t.Context(), agentIDForStep(t, s, started.ID, "build"))
			if err != nil {
				t.Fatal(err)
			}
			return a
		},
			state: func() string { return st.Runs[len(st.Runs)-1].AgentSessionState },
			call: func() (err error) {
				st, err = s.ResumeWorkflow(t.Context(), orch, ResumeWorkflowInput{ItemKey: "TASK-1", Decision: "retry",
					SessionID: "caller", RequestID: "r1"})
				return err
			}}
	},
	"spawn": func(t *testing.T, s *Store, _ *fakeTmux) request {
		orch, _, _ := worker(t, s)
		return request{orch: orch, agent: func() Agent { return roleAgent(t, s, "reviewer") }, call: func() error {
			_, _, err := s.Spawn(t.Context(), SpawnInput{ItemKey: "TASK-1", Role: RoleReviewer, Kind: Fake, Model: "fake-1",
				ParentAgentID: orch.ID, Brief: BriefInput{Objective: "review it"}, SessionID: "caller", RequestID: "r1"})
			return err
		}}
	},
	"spawn a top-level orchestrator": func(t *testing.T, s *Store, _ *fakeTmux) request {
		seedEpicWithTask(t, s)
		return request{agent: func() Agent { return roleAgent(t, s, "orchestrator") }, call: func() error {
			_, _, err := s.StartOrchestrator(t.Context(), OrchestratorInput{ItemKey: "EPIC-1", Kind: Fake, Model: "fake-1"})
			return err
		}}
	},
	"retry": func(t *testing.T, s *Store, _ *fakeTmux) request {
		orch, w, ses := worker(t, s)
		if err := s.SetSessionState(t.Context(), ses.ID, Crashed); err != nil {
			t.Fatal(err)
		}
		return request{orch: orch, agent: func() Agent { return w }, call: func() error {
			_, err := s.Retry(t.Context(), w.Name, "", "caller", "r1")
			return err
		}}
	},
	"resume": func(t *testing.T, s *Store, _ *fakeTmux) request {
		orch, w, ses := worker(t, s)
		if err := s.SetSessionState(t.Context(), ses.ID, Paused); err != nil {
			t.Fatal(err)
		}
		return request{orch: orch, agent: func() Agent { return w }, call: func() error {
			_, err := s.Resume(t.Context(), w.Name, "caller", "r1")
			return err
		}}
	},
}

// replies fails the test when the call does not answer while a launch waits.
func replies(t *testing.T, call func() error) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- call() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no reply while the launch waits for a plugin update")
	}
}

// BUG-302: a launch can wait minutes on a plugin update and the MCP client gives
// up after 60 s, so the reply names the starting agent and does not wait for it.
// The same request sent again starts nothing.
func TestRequestsReplyWhileTheirLaunchWaits(t *testing.T) {
	t.Parallel()
	for name, prepare := range launchRequests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, tm, clk := clockStore(t)
			s.PluginsAfter = func(_ time.Duration, release func()) func() { release(); return func() {} }
			r := prepare(t, s, tm)
			b := blockedLaunch{s: s, tm: tm, clk: clk}
			started := len(tm.started)
			waiting := startPluginUpdate(t, &b)
			replies(t, r.call)
			waitFor(t, waiting, "no launch waited for the plugin update")
			ses, err := s.LatestSession(t.Context(), r.agent().ID)
			if err != nil || ses.State != Spawning {
				t.Fatalf("session after the reply = %s, %v; want spawning", ses.State, err)
			}
			if r.state != nil && r.state() != string(Spawning) {
				t.Errorf("the reply shows the agent's session as %q, want spawning", r.state())
			}
			if r.orch.ID != "" { // a top-level start has no request id
				replies(t, r.call)
			}

			// The board and the menu bar refetch the agent on this event: only now
			// has it a terminal to open.
			changed := agentChanges(t, s, r.agent().Name)
			b.release()
			if n := agentChanges(t, s, r.agent().Name); n <= changed {
				t.Error("no agent.changed event once the pane was started")
			}
			b.tick(t, 5*time.Second)
			after, err := s.LatestSession(t.Context(), r.agent().ID)
			if err != nil || after.ID != ses.ID || !after.State.Live() {
				t.Fatalf("session after the launch = %s %s, %v; want %s live", after.ID, after.State, err, ses.ID)
			}
			if n := len(tm.started) - started; n != 1 {
				t.Fatalf("%d panes were started, want 1: %v", n, tm.started[started:])
			}
		})
	}
}

// A launch that fails once the reply is out is no error of the call any more:
// the parent hears it, and the session is over.
func TestALaunchThatFailsAfterTheReplyReachesTheParent(t *testing.T) {
	t.Parallel()
	for name, prepare := range launchRequests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, tm, clk := clockStore(t)
			s.PluginsAfter = func(_ time.Duration, release func()) func() { release(); return func() {} }
			r := prepare(t, s, tm)
			if r.orch.ID == "" {
				t.Skip("no parent to tell")
			}
			b := blockedLaunch{s: s, tm: tm, clk: clk}
			waiting := startPluginUpdate(t, &b)
			replies(t, r.call)
			waitFor(t, waiting, "no launch waited for the plugin update")
			a := r.agent()
			ses, err := s.LatestSession(t.Context(), a.ID)
			if err != nil {
				t.Fatal(err)
			}
			tm.startErr = errors.New("tmux refuses to start")
			b.release()
			if st, err := s.SessionState(t.Context(), ses.ID); err != nil || st != Failed {
				t.Fatalf("session = %s, %v; want failed", st, err)
			}
			var n int
			if err := s.DB.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM messages WHERE to_agent_id = ? AND kind = 'relay'
				AND json_extract(payload_json, '$.event') = 'failed' AND json_extract(payload_json, '$.agent') = ?
				AND json_extract(payload_json, '$.reason') LIKE '%tmux refuses to start%'`, r.orch.ID, a.Name).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n == 0 {
				t.Fatal("the parent was not told that the launch failed")
			}
		})
	}
}

// What is known before the launch is still the call's own error, and starts nothing.
func TestSpawnStillRefusesInItsReply(t *testing.T) {
	t.Parallel()
	s, b, orch, _ := launchWaitStore(t)
	startPluginUpdate(t, &b)
	started := len(b.tm.started)
	_, _, err := s.Spawn(t.Context(), SpawnInput{ItemKey: "TASK-1", Role: RoleReviewer, Kind: Fake, Model: "no-such-model",
		ParentAgentID: orch.ID, Brief: BriefInput{Objective: "review it"}})
	if err == nil || roleSessions(t, s, "reviewer") != 0 || len(b.tm.started) != started {
		t.Fatalf("spawn on an unknown model = %v with %d sessions, want an error and none", err, roleSessions(t, s, "reviewer"))
	}
}

// An agent cancelled while its launch waits never gets a pane: it would run on
// beside whatever replaced it.
func TestCancelWhileTheLaunchWaitsStartsNoPane(t *testing.T) {
	t.Parallel()
	s, b, orch, _ := launchWaitStore(t)
	started := len(b.tm.started)
	waiting := startPluginUpdate(t, &b)
	ctx := t.Context()
	go func() {
		_, _, _ = s.Spawn(ctx, SpawnInput{ItemKey: "TASK-1", Role: RoleReviewer, Kind: Fake, Model: "fake-1",
			ParentAgentID: orch.ID, Brief: BriefInput{Objective: "review it"}})
	}()
	waitFor(t, waiting, "no launch waited for the plugin update")
	reviewer := roleAgent(t, s, "reviewer")
	if _, err := s.Cancel(ctx, reviewer.Name, "", ""); err != nil {
		t.Fatal(err)
	}
	b.release()
	b.tick(t, 5*time.Second)
	if ses, err := s.LatestSession(ctx, reviewer.ID); err != nil || ses.State != Cancelled || len(b.tm.started) != started {
		t.Fatalf("session = %s, %v with %d new panes; want cancelled and none", ses.State, err, len(b.tm.started)-started)
	}
}

func agentChanges(t *testing.T, s *Store, name string) int {
	t.Helper()
	var n int
	if err := s.DB.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM events WHERE type = ?
		AND payload_json LIKE ?`, events.AgentChanged, `%"name":"`+name+`"%`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// What a hosted assistant starts shows once in the item's activity: the event
// for the started pane is the daemon's own.
func TestAnAssistantsStartShowsOnceInTheActivity(t *testing.T) {
	t.Parallel()
	s, _, orch, _ := launchWaitStore(t)
	ctx := attribution.With(t.Context(), attribution.Who{GrantID: "g1", ClientName: "assistant"})
	if _, _, err := s.Spawn(ctx, SpawnInput{ItemKey: "TASK-1", Role: RoleReviewer, Kind: Fake, Model: "fake-1",
		ParentAgentID: orch.ID, Brief: BriefInput{Objective: "review it"}}); err != nil {
		t.Fatal(err)
	}
	evs, err := s.Events.ForItem(t.Context(), "EPIC-1", 100)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range evs {
		if e.Type == events.AgentChanged {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("the activity shows the start %d times, want once", n)
	}
}

// A tree paused again while its orchestrator's resume still waits to launch
// stays paused as a whole, and the next resume brings all of it back. A handoff
// is no such pause: a successor goes on, and its children with it.
func TestPausingAgainWhileTheResumeWaitsKeepsTheChildrenPaused(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		meanwhile func(s *Store, orch Agent) error
		back      bool // the children come back with this resume
	}{
		"nothing": {func(*Store, Agent) error { return nil }, true},
		"handoff": {func(s *Store, orch Agent) error {
			_, err := s.RequestReplacement(context.Background(), orch.ID, ModeHandoff, "replace", "")
			return err
		}, true},
		"subtree pause": {func(s *Store, orch Agent) error {
			_, err := s.Pause(context.Background(), orch.Name, "subtree")
			return err
		}, false},
		"session pause": {func(s *Store, orch Agent) error {
			_, err := s.Pause(context.Background(), orch.Name, "session")
			return err
		}, false},
		"pause all": {func(s *Store, _ Agent) error { _, err := s.PauseAll(context.Background()); return err }, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, b, orch, w := launchWaitStore(t)
			markPaused(t, s, orch.ID, "subtree", true)
			old := markPaused(t, s, w.ID, "subtree", false)
			resumed := func() bool {
				ses, err := s.LatestSession(t.Context(), w.ID)
				if err != nil {
					t.Fatal(err)
				}
				return ses.ID != old.ID && ses.State.Live()
			}
			waiting := startPluginUpdate(t, &b)
			replies(t, func() error { _, err := s.Resume(t.Context(), orch.Name, "", ""); return err })
			waitFor(t, waiting, "no launch waited for the plugin update")
			if err := tc.meanwhile(s, orch); err != nil {
				t.Fatal(err)
			}
			b.release()
			if got := resumed(); got != tc.back {
				t.Fatalf("the child came back: %v, want %v", got, tc.back)
			}
			if tc.back {
				return
			}
			// The orchestrator's own pause ends; its scope and root mark stay as they are.
			mustExec(t, s.DB, `UPDATE sessions SET state = 'paused' WHERE agent_id = ? AND state IN ('spawning', 'running', 'pause_requested')`, orch.ID)
			if _, err := s.Resume(t.Context(), orch.Name, "", ""); err != nil {
				t.Fatal(err)
			}
			if !resumed() {
				t.Fatal("the child stays paused after its orchestrator was resumed")
			}
		})
	}
}
