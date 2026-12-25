package install

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/execx"
)

// The states of a self-update run.
const (
	RunRunning = "running"
	RunOK      = "ok"
	RunFailed  = "failed"
)

// helperLabel names the detached helper job (launchd label, systemd unit).
const helperLabel = "dev.swarm.update"

// SelfUpdateStep is one command the helper ran.
type SelfUpdateStep struct {
	Name  string    `json:"name"`
	OK    bool      `json:"ok"`
	Error string    `json:"error,omitempty"`
	At    time.Time `json:"at"`
}

// SelfUpdateRun is the result of the last approved update, written by the helper after each step.
type SelfUpdateRun struct {
	SHA        string           `json:"sha"`
	State      string           `json:"state"`
	StartedAt  time.Time        `json:"started_at"`
	FinishedAt time.Time        `json:"finished_at,omitzero"`
	Steps      []SelfUpdateStep `json:"steps,omitempty"`
	Failed     string           `json:"failed,omitempty"` // the step that stopped the run
	Error      string           `json:"error,omitempty"`
	Reported   bool             `json:"reported,omitempty"` // the failure was announced
}

// SelfUpdateRunPath is the run's state file under the Swarm home. It is a file of its own, not part
// of the hourly check's state, so the check never overwrites what the helper wrote.
func SelfUpdateRunPath(home string) string {
	return filepath.Join(home, "state", "self-update-run.json")
}

// ReadSelfUpdateRun reads the last run; ok is false when there was none.
func ReadSelfUpdateRun(home string) (run SelfUpdateRun, ok bool) {
	b, err := os.ReadFile(SelfUpdateRunPath(home))
	if err != nil || json.Unmarshal(b, &run) != nil {
		return SelfUpdateRun{}, false
	}
	return run, true
}

func writeSelfUpdateRun(home string, run SelfUpdateRun) error {
	b, err := json.MarshalIndent(run, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(SelfUpdateRunPath(home), append(b, '\n'))
}

// BeginSelfUpdateRun records that an approved update started for sha.
func BeginSelfUpdateRun(home, sha string, now time.Time) error {
	return writeSelfUpdateRun(home, SelfUpdateRun{SHA: sha, State: RunRunning, StartedAt: now})
}

// FailSelfUpdateRun records an update that stopped at step before the helper ran. The caller
// returns err to the user, so the failure counts as announced.
func FailSelfUpdateRun(home, sha, step string, err error, now time.Time) {
	_ = writeSelfUpdateRun(home, SelfUpdateRun{SHA: sha, State: RunFailed, StartedAt: now, FinishedAt: now,
		Failed: step, Error: err.Error(), Reported: true})
}

// StepRunner runs one helper command in dir with exactly env as its environment.
type StepRunner func(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error)

// RunStep is the real StepRunner: no inherited environment, so the helper builds with the PATH
// recorded at install, not whatever the service manager gave it.
func RunStep(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env = dir, env
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.Bytes(), err
}

// SelfUpdateApply is the helper's work: pull, build, install, register, restart.
type SelfUpdateApply struct {
	Cfg Config
	Run StepRunner
	Now func() time.Time
}

// errTail is how much of a failed command's output a run keeps.
const errTail = 2000

// Do runs the steps in order and stops at the first failure. Pull and build only touch the
// checkout, so a failure there leaves the installed daemon and Swarm.app as they were. The
// result is written to the run state after every step.
func (a SelfUpdateApply) Do(ctx context.Context) error {
	src := a.Cfg.ReadSource()
	env := []string{"PATH=" + src.Path, "HOME=" + a.Cfg.UserHome, "USER=" + a.Cfg.User}
	bin := filepath.Join(a.Cfg.Home, "bin", "swarm")
	linux := a.Cfg.Manager == Systemd

	build := []string{"make", "build", "app"}
	install := []string{"make", "-o", "build", "-o", "app", "install", "PREFIX=" + a.Cfg.Home}
	if linux { // no menu bar app on Linux
		build = []string{"make", "build"}
		install = []string{"make", "-o", "build", "install", "PREFIX=" + a.Cfg.Home}
	}
	steps := []struct {
		name string
		dir  string
		argv []string
	}{
		{"pull", src.Checkout, nil}, // a.pull, not a single command
		{"build", src.Checkout, build},
		{"install", src.Checkout, install},
		{"register", "", []string{bin, "install", "--yes", "--no-plugins", "--home", a.Cfg.Home}}, // plugins under running agents are the hourly updater's
		// swarm restart is bootout, wait for the unload, bootstrap: never launchctl kickstart -k
		// for a replaced binary (launchd kills it with OS_REASON_CODESIGNING).
		{"restart", "", []string{bin, "restart", "--home", a.Cfg.Home}},
	}

	// Only an approval starts a run. A helper that finds none (launchd relaunching it after a
	// finished run, or someone running it by hand) does nothing, so it can't redo a failed update
	// or announce it again.
	run, ok := ReadSelfUpdateRun(a.Cfg.Home)
	if !ok || run.State != RunRunning {
		return errors.New("no approved Swarm update is running")
	}
	run.Steps, run.Failed, run.Error, run.FinishedAt = nil, "", "", time.Time{}
	save := func() {
		if err := writeSelfUpdateRun(a.Cfg.Home, run); err != nil {
			fmt.Fprintf(os.Stderr, "swarm update: state not saved: %v\n", err)
		}
	}
	save()
	for _, s := range steps {
		var out []byte
		var err error
		if s.name == "pull" {
			out, err = a.pull(ctx, s.dir, env, run.SHA)
		} else {
			out, err = a.Run(ctx, s.dir, env, s.argv[0], s.argv[1:]...)
		}
		step := SelfUpdateStep{Name: s.name, OK: err == nil, At: a.Now()}
		if err != nil {
			step.Error = err.Error()
			run.State, run.Failed, run.FinishedAt = RunFailed, s.name, a.Now()
			if s.name == "pull" {
				run.Error = fmt.Sprintf("%v: %s", err, tail(out))
			} else {
				run.Error = fmt.Sprintf("%s: %v: %s", strings.Join(s.argv, " "), err, tail(out))
			}
		}
		run.Steps = append(run.Steps, step)
		if err != nil {
			save()
			return fmt.Errorf("%s: %w", s.name, err)
		}
		if s.name == "pull" { // record the commit the checkout is at: what the build installs
			if head, err := a.Run(ctx, src.Checkout, env, "git", "rev-parse", "HEAD"); err == nil {
				run.SHA = strings.TrimSpace(string(head))
			}
		}
		save()
	}
	run.State, run.FinishedAt = RunOK, a.Now()
	save()
	return nil
}

// pull moves the checkout to sha, the commit the user approved, and nothing else: the check that
// offered it ran earlier, so the helper first re-checks what that check required (the checkout is
// on main, has no commit of its own and no uncommitted change), then fetches and fast-forwards to
// exactly sha, which may be older than origin/main by now. It returns the output of the command
// that failed.
func (a SelfUpdateApply) pull(ctx context.Context, dir string, env []string, sha string) ([]byte, error) {
	if sha == "" {
		return nil, errors.New("no approved commit is recorded")
	}
	git := func(args ...string) ([]byte, error) { return a.Run(ctx, dir, env, "git", args...) }
	if dirty, err := git("status", "--porcelain", "--untracked-files=no"); err != nil || strings.TrimSpace(string(dirty)) != "" {
		return dirty, errors.New("the checkout has uncommitted changes")
	}
	if branch, err := git("symbolic-ref", "--short", "-q", "HEAD"); err != nil || strings.TrimSpace(string(branch)) != "main" {
		return branch, fmt.Errorf("the checkout is on %q, not main", strings.TrimSpace(string(branch)))
	}
	if out, err := git("fetch", "--quiet", "origin"); err != nil {
		return out, err
	}
	out, err := git("rev-list", "--count", "origin/main..HEAD")
	if n, convErr := strconv.Atoi(strings.TrimSpace(string(out))); err != nil || convErr != nil || n > 0 {
		return out, errors.New("the checkout has commits that are not on origin/main")
	}
	return git("merge", "--ff-only", sha)
}

func tail(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > errTail {
		s = "…" + s[len(s)-errTail:]
	}
	return s
}

// StartSelfUpdateHelper starts `swarm update --apply` detached from the daemon, so it survives the
// daemon's restart: a launchd job of its own on macOS, a transient systemd user unit on Linux. The
// job gets the PATH recorded at install.
func (c Config) StartSelfUpdateHelper(ctx context.Context, run execx.Runner) error {
	src := c.ReadSource()
	bin := filepath.Join(c.Home, "bin", "swarm")
	apply := []string{bin, "update", "--apply", "--home", c.Home}
	log := c.Logs("self-update.log")
	if c.Manager == Systemd {
		_, _ = run(ctx, "systemctl", "--user", "reset-failed", helperLabel+".service") // a failed earlier run keeps the unit name
		args := append([]string{"--user", "--unit=" + helperLabel, "--collect", "--setenv=PATH=" + src.Path,
			"--setenv=HOME=" + c.UserHome, "--property=StandardOutput=append:" + log, "--property=StandardError=append:" + log, "--"}, apply...)
		if _, err := run(ctx, "systemd-run", args...); err != nil {
			return fmt.Errorf("systemd-run: %w", err)
		}
		return nil
	}
	_, _ = run(ctx, "launchctl", "remove", helperLabel) // a finished earlier job keeps the label
	args := append([]string{"submit", "-l", helperLabel, "-o", log, "-e", log, "--",
		"/usr/bin/env", "PATH=" + src.Path, "HOME=" + c.UserHome, "USER=" + c.User}, apply...)
	if _, err := run(ctx, "launchctl", args...); err != nil {
		return fmt.Errorf("launchctl submit: %w", err)
	}
	return nil
}

// RemoveSelfUpdateHelper removes the helper's launchd job once its run is over. launchd keeps a
// submitted job alive and starts it again after it exits, whatever its exit status, so the job
// must go. A transient systemd unit is collected when it exits.
func (c Config) RemoveSelfUpdateHelper(ctx context.Context, run execx.Runner) {
	if c.Manager != Systemd {
		_, _ = run(ctx, "launchctl", "remove", helperLabel)
	}
}

// ReportRun announces a failed update run once, however it was noticed: by WatchRun while the
// daemon waited for the helper, or by the hourly pass after the daemon restarted.
func (u *SelfUpdater) ReportRun(ctx context.Context) {
	run, ok := ReadSelfUpdateRun(u.Cfg.Home)
	if !ok || run.State != RunFailed || run.Reported || u.NotifyFailed == nil {
		return
	}
	run.Reported = true
	if err := writeSelfUpdateRun(u.Cfg.Home, run); err != nil {
		u.logf("swarm update: state not saved: %v", err)
		return // announced next time, rather than every time
	}
	u.NotifyFailed(ctx, run)
}

// WatchRun polls the helper's run state until it is no longer running, announcing a failure.
func (u *SelfUpdater) WatchRun(ctx context.Context) {
	for {
		u.ReportRun(ctx)
		if run, ok := ReadSelfUpdateRun(u.Cfg.Home); !ok || run.State != RunRunning {
			return
		}
		if !u.wait(ctx, 3*time.Second) {
			return
		}
	}
}

func (u *SelfUpdater) wait(ctx context.Context, d time.Duration) bool {
	if u.Wait != nil {
		return u.Wait(ctx, d)
	}
	return sleepCtx(ctx, d)
}
