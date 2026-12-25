package runtime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/install"
)

// startSeenTmux reads a plugin file at the moment the agent's pane starts, which
// is after the launch had to settle with any running update.
type startSeenTmux struct {
	*fakeTmux
	plugin string
	seen   string
}

func (t *startSeenTmux) Start(ctx context.Context, name, cwd string, env map[string]string, argv []string) error {
	b, _ := os.ReadFile(t.plugin)
	t.seen = string(b)
	return t.fakeTmux.Start(ctx, name, cwd, env, argv)
}

func startFake(t *testing.T, s *Store, name string) (Agent, error) {
	t.Helper()
	_, a, _, err := s.StartSpike(context.Background(), SpikeInput{Name: name, Intent: "debug", Kind: Fake, Model: "fake-1", Request: "look"})
	return a, err
}

func TestLaunchDuringAPluginUpdateWaitsAndStartsOnTheCompleteNewCopy(t *testing.T) {
	s, tm, _ := newStore(t)
	plugin := filepath.Join(s.Home, "plugin.txt")
	endUpdate, err := install.TryLockPlugins(s.Home)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(plugin, []byte("new-half"), 0o644) // the update is midway
	waits := 0
	s.PluginsWait = func(context.Context, time.Duration) bool {
		waits++
		os.WriteFile(plugin, []byte("new-half new-other-half"), 0o644)
		endUpdate()
		return true
	}
	obs := &startSeenTmux{fakeTmux: tm, plugin: plugin}
	s.Tmux = obs
	if _, err := startFake(t, s, "during-update"); err != nil {
		t.Fatal(err)
	}
	if waits == 0 {
		t.Fatal("the launch did not wait for the running update")
	}
	if obs.seen != "new-half new-other-half" {
		t.Fatalf("the agent started on %q, want the complete new copy", obs.seen)
	}
}

func TestPluginsStayHeldUntilTheAgentsFirstHook(t *testing.T) {
	s, _, _ := newStore(t)
	s.PluginsAfter = func(time.Duration, func()) func() { return func() {} } // the window never ends in this test
	a, err := startFake(t, s, "first-hook")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := install.TryLockPlugins(s.Home); !errors.Is(err, install.ErrPluginsBusy) {
		t.Fatalf("an update could start while a fresh agent had not had its first hook: %v", err)
	}
	ses, err := s.LatestSession(context.Background(), a.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.NoteHookTurn(ses.ID, Fake, "SessionStart", false, "")
	release, err := install.TryLockPlugins(s.Home)
	if err != nil {
		t.Fatalf("the plugins stayed held after the agent's first hook: %v", err)
	}
	release()
}

func TestPluginsAreReleasedWhenNoHookComesInTheLaunchWindow(t *testing.T) {
	s, _, _ := newStore(t)
	var windowEnds func()
	s.PluginsAfter = func(_ time.Duration, f func()) func() { windowEnds = f; return func() {} }
	if _, err := startFake(t, s, "silent-agent"); err != nil {
		t.Fatal(err)
	}
	if windowEnds == nil {
		t.Fatal("no release was scheduled for an agent that never says a hook")
	}
	windowEnds()
	release, err := install.TryLockPlugins(s.Home)
	if err != nil {
		t.Fatalf("the plugins stayed held after the launch window: %v", err)
	}
	release()
}

func TestAFailedLaunchDoesNotHoldThePlugins(t *testing.T) {
	s, tm, _ := newStore(t)
	s.PluginsAfter = func(time.Duration, func()) func() { return func() {} }
	tm.startErr = errors.New("tmux refused")
	a, err := startFake(t, s, "never-starts")
	if err != nil {
		t.Fatal(err)
	}
	if ses, err := s.LatestSession(t.Context(), a.ID); err != nil || ses.State != Failed {
		t.Fatalf("session = %s, %v; the launch should have failed", ses.State, err)
	}
	release, err := install.TryLockPlugins(s.Home)
	if err != nil {
		t.Fatalf("a launch that failed left the plugins held: %v", err)
	}
	release()
}

func TestAStuckUpdateNeverBlocksALaunchForever(t *testing.T) {
	s, tm, _ := newStore(t)
	s.PluginsAfter = func(time.Duration, func()) func() { return func() {} }
	stuck, err := install.TryLockPlugins(s.Home)
	if err != nil {
		t.Fatal(err)
	}
	defer stuck()
	s.PluginsWait = func(context.Context, time.Duration) bool { return true } // time passes instantly
	if _, err := startFake(t, s, "behind-stuck-update"); err != nil {
		t.Fatalf("the launch failed behind an update that never ended: %v", err)
	}
	if len(tm.started) != 1 {
		t.Fatalf("started = %v, want the agent to start unlocked", tm.started)
	}
}

func TestALaunchBehindAPluginUpdateSaysSoInTheLog(t *testing.T) {
	for _, tc := range []struct {
		name      string
		updating  bool
		wantLines int
	}{
		{"update running", true, 2}, // the wait starts, the wait ends
		{"no update", false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, _ := newStore(t)
			var logs []string
			s.Log = func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) }
			if tc.updating {
				endUpdate, err := install.TryLockPlugins(s.Home)
				if err != nil {
					t.Fatal(err)
				}
				s.PluginsWait = func(context.Context, time.Duration) bool { endUpdate(); return true }
			}
			if _, err := startFake(t, s, "log-wait"); err != nil {
				t.Fatal(err)
			}
			var waitLines []string
			for _, l := range logs {
				if strings.HasPrefix(l, "start session ") && strings.Contains(strings.ToLower(l), "plugin") {
					waitLines = append(waitLines, l)
				}
			}
			if len(waitLines) != tc.wantLines {
				t.Fatalf("plugin log lines = %q, want %d", waitLines, tc.wantLines)
			}
		})
	}
}
