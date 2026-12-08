package install

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// stepRig is a fake StepRunner that records every command with its dir and env and fails the one
// that starts with failOn.
type stepRig struct {
	calls  []string
	dirs   []string
	envs   [][]string
	failOn string
	dirty  string // what `git status --porcelain` prints; empty is a clean tree
}

func (r *stepRig) run(_ context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
	cmd := strings.Join(append([]string{name}, args...), " ")
	r.calls = append(r.calls, cmd)
	r.dirs = append(r.dirs, dir)
	r.envs = append(r.envs, env)
	if r.failOn != "" && strings.HasPrefix(cmd, r.failOn) {
		return []byte("boom output"), errors.New("exit status 2")
	}
	if strings.HasPrefix(cmd, "git status --porcelain") {
		return []byte(r.dirty), nil
	}
	if strings.HasPrefix(cmd, "git rev-parse HEAD") {
		return []byte("abc123def456\n"), nil
	}
	return nil, nil
}

func newApply(t *testing.T, manager ServiceManager) (SelfUpdateApply, *stepRig, Config) {
	t.Helper()
	cfg := Config{Home: t.TempDir(), Path: "/usr/bin", Manager: manager, UserHome: "/Users/me", User: "me"}
	if err := cfg.RecordSource("/src/swarmrun", "/opt/go/bin:/usr/bin"); err != nil {
		t.Fatal(err)
	}
	rig := &stepRig{}
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	if err := BeginSelfUpdateRun(cfg.Home, "approved-sha", now); err != nil { // approving the request is what starts a run
		t.Fatal(err)
	}
	return SelfUpdateApply{Cfg: cfg, Run: rig.run, Now: func() time.Time { now = now.Add(time.Second); return now }}, rig, cfg
}

func stepNames(run SelfUpdateRun) []string {
	var out []string
	for _, s := range run.Steps {
		out = append(out, s.Name)
	}
	return out
}

func TestApplyBuildsBeforeInstallingAndRestartsLast(t *testing.T) {
	a, rig, cfg := newApply(t, Launchd)
	if err := a.Do(context.Background()); err != nil {
		t.Fatal(err)
	}
	idx := func(prefix string) int {
		return slices.IndexFunc(rig.calls, func(c string) bool { return strings.HasPrefix(c, prefix) })
	}
	pull, build, install, register, restart := idx("git pull --ff-only"), idx("make build app"), idx("make -o build -o app install"), idx(cfg.Home+"/bin/swarm install --yes --no-plugins"), idx(cfg.Home+"/bin/swarm restart")
	if pull < 0 || !(pull < build && build < install && install < register && register < restart) {
		t.Fatalf("commands = %q; want pull, build, install, register, restart in that order", rig.calls)
	}
	for _, c := range rig.calls {
		if strings.Contains(c, "kickstart") {
			t.Fatalf("%q: restarting a replaced binary with kickstart gets it killed by launchd (OS_REASON_CODESIGNING)", c)
		}
	}
	run, ok := ReadSelfUpdateRun(cfg.Home)
	if !ok || run.State != RunOK || run.SHA != "abc123def456" || !slices.Equal(stepNames(run), []string{"pull", "build", "install", "register", "restart"}) {
		t.Fatalf("run = %+v, want an ok run of five steps that recorded the pulled sha", run)
	}
}

func TestApplyRunsStepsInTheCheckoutWithTheRecordedPath(t *testing.T) {
	a, rig, _ := newApply(t, Launchd)
	if err := a.Do(context.Background()); err != nil {
		t.Fatal(err)
	}
	for i, c := range rig.calls {
		if strings.HasPrefix(c, "git") || strings.HasPrefix(c, "make") {
			if rig.dirs[i] != "/src/swarmrun" {
				t.Errorf("%q ran in %q, want the recorded checkout", c, rig.dirs[i])
			}
		}
		if !slices.Contains(rig.envs[i], "PATH=/opt/go/bin:/usr/bin") || !slices.Contains(rig.envs[i], "HOME=/Users/me") {
			t.Errorf("%q env = %q, want the recorded PATH and HOME", c, rig.envs[i])
		}
	}
}

func TestApplyOnLinuxSkipsTheMacApp(t *testing.T) {
	a, rig, _ := newApply(t, Systemd)
	if err := a.Do(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, c := range rig.calls {
		if strings.HasPrefix(c, "make") && strings.Contains(c, "app") {
			t.Fatalf("%q: there is no menu bar app to build on Linux", c)
		}
	}
}

func TestApplyStopsAtTheFirstFailureAndNeverInstallsAfterABadPullOrBuild(t *testing.T) {
	for _, tc := range []struct {
		failOn, step string
		later        []string // commands that must not have run
	}{
		{"git pull", "pull", []string{"make", "swarm"}},
		{"make build app", "build", []string{"make -o", "/bin/swarm"}},
		{"make -o build", "install", []string{"/bin/swarm"}},
		{"/bin/swarm install", "register", []string{"/bin/swarm restart"}},
		{"/bin/swarm restart", "restart", nil},
	} {
		t.Run(tc.step, func(t *testing.T) {
			a, rig, cfg := newApply(t, Launchd)
			rig.failOn = tc.failOn
			if tc.failOn == "/bin/swarm install" || tc.failOn == "/bin/swarm restart" {
				rig.failOn = cfg.Home + tc.failOn
			}
			if err := a.Do(context.Background()); err == nil {
				t.Fatal("Do succeeded although a step failed")
			}
			for _, c := range rig.calls {
				for _, later := range tc.later {
					if strings.Contains(c, later) && !strings.HasPrefix(c, rig.failOn) {
						t.Fatalf("%q ran after the %s step failed: %q", c, tc.step, rig.calls)
					}
				}
			}
			run, _ := ReadSelfUpdateRun(cfg.Home)
			if run.State != RunFailed || run.Failed != tc.step || !strings.Contains(run.Error, "boom output") || run.FinishedAt.IsZero() {
				t.Fatalf("run = %+v, want a failed run at %s that keeps the command's output", run, tc.step)
			}
		})
	}
}

func TestApplyReportsThatAFailedBuildLeftTheInstalledSwarmAlone(t *testing.T) {
	a, rig, cfg := newApply(t, Launchd)
	rig.failOn = "make build app"
	_ = a.Do(context.Background())
	for _, c := range rig.calls {
		if strings.Contains(c, "install") {
			t.Fatalf("%q: nothing may be installed when the build failed", c)
		}
	}
	if run, _ := ReadSelfUpdateRun(cfg.Home); run.State != RunFailed {
		t.Fatalf("run = %+v", run)
	}
}

func TestBeginSelfUpdateRunMarksItRunningUntilTheHelperFinishes(t *testing.T) {
	cfg := Config{Home: t.TempDir()}
	now := time.Now()
	if err := BeginSelfUpdateRun(cfg.Home, "deadbeef", now); err != nil {
		t.Fatal(err)
	}
	run, ok := ReadSelfUpdateRun(cfg.Home)
	if !ok || run.State != RunRunning || run.SHA != "deadbeef" {
		t.Fatalf("run = %+v, want one running for deadbeef", run)
	}
}

func TestSelfUpdateHelperStartsDetachedWithTheRecordedPath(t *testing.T) {
	for _, tc := range []struct {
		name    string
		manager ServiceManager
		want    []string // tokens that must appear in the start command
	}{
		{"launchd", Launchd, []string{"launchctl", "submit", "PATH=/opt/go/bin:/usr/bin", "--apply"}},
		{"systemd", Systemd, []string{"systemd-run", "--user", "--setenv=PATH=/opt/go/bin:/usr/bin", "--apply"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Config{Home: t.TempDir(), Path: "/usr/bin", Manager: tc.manager, UserHome: "/Users/me", User: "me"}
			if err := cfg.RecordSource("/src/swarmrun", "/opt/go/bin:/usr/bin"); err != nil {
				t.Fatal(err)
			}
			var started string
			cmdRun := func(ctx context.Context, name string, args ...string) ([]byte, error) {
				line := strings.Join(append([]string{name}, args...), " ")
				if strings.Contains(line, "--apply") {
					started = line
				}
				return nil, nil
			}
			if err := cfg.StartSelfUpdateHelper(context.Background(), cmdRun); err != nil {
				t.Fatal(err)
			}
			for _, tok := range tc.want {
				if !strings.Contains(started, tok) {
					t.Fatalf("start command = %q, missing %q", started, tok)
				}
			}
			if strings.Contains(started, "kickstart") {
				t.Fatalf("start command = %q", started)
			}
			if !strings.Contains(started, cfg.Home+"/bin/swarm") {
				t.Fatalf("start command = %q, want it to run the installed swarm binary", started)
			}
		})
	}
}

func TestSelfUpdateHelperStartFailureIsReturned(t *testing.T) {
	cfg := Config{Home: t.TempDir(), Path: "/usr/bin"}
	err := cfg.StartSelfUpdateHelper(context.Background(), func(_ context.Context, name string, args ...string) ([]byte, error) {
		if len(args) > 0 && args[0] == "submit" {
			return nil, errors.New("launchctl: Bootstrap failed")
		}
		return nil, nil
	})
	if err == nil || !strings.Contains(err.Error(), "Bootstrap failed") {
		t.Fatalf("err = %v, want the submit error", err)
	}
}

func TestSelfUpdateAnnouncesAFailedRunOnceWhoeverNoticesIt(t *testing.T) {
	r := newRig(t)
	var told []SelfUpdateRun
	r.up.NotifyFailed = func(_ context.Context, run SelfUpdateRun) { told = append(told, run) }
	ctx := context.Background()

	// An ok run, or one still running, is not announced.
	if err := BeginSelfUpdateRun(r.cfg.Home, "abc", time.Now()); err != nil {
		t.Fatal(err)
	}
	r.up.ReportRun(ctx)
	if len(told) != 0 {
		t.Fatalf("announced a run that is still going: %+v", told)
	}

	a := SelfUpdateApply{Cfg: r.cfg, Now: time.Now, Run: func(context.Context, string, []string, string, ...string) ([]byte, error) {
		return []byte("no such target"), errors.New("exit status 2")
	}}
	_ = a.Do(ctx)
	r.up.ReportRun(ctx)
	r.newUpdater().ReportRun(ctx) // as after a daemon restart; its NotifyFailed is nil, and the file says it was told
	r.up.ReportRun(ctx)
	if len(told) != 1 || told[0].State != RunFailed || told[0].Failed != "pull" {
		t.Fatalf("announced %+v, want the failed run exactly once", told)
	}
	if run, _ := ReadSelfUpdateRun(r.cfg.Home); !run.Reported {
		t.Fatal("the run was not marked announced")
	}
}

func TestWatchRunStopsOnceTheHelperFinishesAndAnnouncesAFailure(t *testing.T) {
	r := newRig(t)
	var told int
	r.up.NotifyFailed = func(context.Context, SelfUpdateRun) { told++ }
	if err := BeginSelfUpdateRun(r.cfg.Home, "abc", time.Now()); err != nil {
		t.Fatal(err)
	}
	polls := 0
	r.up.Wait = func(context.Context, time.Duration) bool {
		polls++
		if polls == 2 { // the helper fails while the daemon waits
			a := SelfUpdateApply{Cfg: r.cfg, Now: time.Now, Run: func(context.Context, string, []string, string, ...string) ([]byte, error) {
				return nil, errors.New("exit status 2")
			}}
			_ = a.Do(context.Background())
		}
		return polls < 10
	}
	r.up.WatchRun(context.Background())
	if told != 1 || polls != 2 {
		t.Fatalf("told %d times after %d polls, want 1 after 2", told, polls)
	}
}

func TestApplyDoesNothingWhenNoApprovedRunIsInProgress(t *testing.T) {
	for _, state := range []string{RunFailed, RunOK} { // what a launchd relaunch of the helper finds
		t.Run(state, func(t *testing.T) {
			a, rig, cfg := newApply(t, Launchd)
			if err := writeSelfUpdateRun(cfg.Home, SelfUpdateRun{SHA: "abc", State: state, Failed: "build", Error: "boom", Reported: true}); err != nil {
				t.Fatal(err)
			}
			if err := a.Do(context.Background()); err == nil {
				t.Fatal("Do succeeded without an approved run")
			}
			if len(rig.calls) != 0 {
				t.Fatalf("commands = %q, want none: a relaunched helper must not pull, build or install again", rig.calls)
			}
			if run, _ := ReadSelfUpdateRun(cfg.Home); run.State != state || !run.Reported {
				t.Fatalf("run = %+v, want the finished run left as it was, still announced", run)
			}
		})
	}
}

func TestSelfUpdateHelperJobIsRemovedWhenItFinishes(t *testing.T) {
	for _, tc := range []struct {
		name    string
		manager ServiceManager
		want    string // "" when the service manager cleans up by itself
	}{
		{"launchd", Launchd, "launchctl remove " + helperLabel},
		{"systemd", Systemd, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Config{Home: t.TempDir(), Manager: tc.manager}
			var calls []string
			cfg.RemoveSelfUpdateHelper(context.Background(), func(_ context.Context, name string, args ...string) ([]byte, error) {
				calls = append(calls, strings.Join(append([]string{name}, args...), " "))
				return nil, nil
			})
			if tc.want == "" && len(calls) != 0 || tc.want != "" && !slices.Equal(calls, []string{tc.want}) {
				t.Fatalf("commands = %q, want %q: launchd keeps a submitted job alive and reruns it unless it is removed", calls, tc.want)
			}
		})
	}
}

// The check that offered the update ran hours ago; the user may have edited the checkout since.
func TestApplyRefusesADirtyCheckoutBeforePulling(t *testing.T) {
	a, rig, cfg := newApply(t, Launchd)
	rig.dirty = " M internal/install/agents.go\n"
	if err := a.Do(context.Background()); err == nil {
		t.Fatal("Do succeeded on a dirty checkout")
	}
	for _, c := range rig.calls {
		if strings.HasPrefix(c, "git pull") || strings.HasPrefix(c, "make") {
			t.Fatalf("ran %q on a dirty checkout; calls = %q", c, rig.calls)
		}
	}
	run, _ := ReadSelfUpdateRun(cfg.Home)
	if run.State != RunFailed || run.Failed != "pull" || !strings.Contains(run.Error, "uncommitted changes") || !strings.Contains(run.Error, "agents.go") {
		t.Fatalf("run = %+v, want a failed pull that names the uncommitted changes", run)
	}
}
