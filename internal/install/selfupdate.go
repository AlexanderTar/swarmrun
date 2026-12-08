package install

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/execx"
)

// UpdateInfo is a commit on origin/main that is not installed yet.
type UpdateInfo struct {
	SHA     string `json:"sha"`
	Subject string `json:"subject"`
}

// SelfUpdateState is what the hourly check remembers; swarm doctor reads it.
type SelfUpdateState struct {
	CheckedAt time.Time   `json:"checked_at,omitzero"`
	Ready     *UpdateInfo `json:"ready,omitempty"`    // origin/main is ahead, the tree is clean and fast-forwards
	Warn      string      `json:"warn,omitempty"`     // why an update can't be offered
	Notified  string      `json:"notified,omitempty"` // the last origin/main sha the user was told about
}

// SelfUpdateStatePath is the state file under the Swarm home.
func SelfUpdateStatePath(home string) string { return filepath.Join(home, "state", "self-update.json") }

// ReadSelfUpdateState reads the state file; a missing or unreadable one is empty.
func ReadSelfUpdateState(home string) SelfUpdateState {
	var st SelfUpdateState
	if b, err := os.ReadFile(SelfUpdateStatePath(home)); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	return st
}

// ErrUpdateDeclined is what SelfUpdater.Open returns for a sha the user already sent back: no
// request, no notice and no WARN, until origin/main moves on.
var ErrUpdateDeclined = errors.New("update declined")

// SelfUpdater is the hourly check for a newer Swarm on origin/main.
type SelfUpdater struct {
	Cfg    Config
	Run    execx.Runner
	Now    func() time.Time
	Open   func(ctx context.Context, u UpdateInfo) error // keeps one open swarm_update request for u
	Notify func(ctx context.Context, u UpdateInfo)       // tells the user; called once per origin/main sha
	Close  func(ctx context.Context) error               // withdraws the open request once nothing is left to update
	Log    func(format string, args ...any)

	NotifyFailed func(ctx context.Context, run SelfUpdateRun)    // tells the user an approved update failed; nil says nothing
	Wait         func(ctx context.Context, d time.Duration) bool // WatchRun's pause; false once ctx is done; nil sleeps for real
}

// Pass fetches the recorded checkout and records whether an update is ready: origin/main is
// ahead and the checkout is on main, clean and fast-forwardable. Anything else that stops an
// update is a WARN reason in the state file, never a request.
func (u *SelfUpdater) Pass(ctx context.Context) {
	u.ReportRun(ctx) // a failure the daemon missed because it restarted
	st := ReadSelfUpdateState(u.Cfg.Home)
	st.CheckedAt = u.Now()
	st.Ready, st.Warn = nil, ""
	dir := u.Cfg.ReadSource().Checkout
	ready, warn := u.check(ctx, dir)
	st.Warn = warn
	if ready == nil && warn == "" && u.Close != nil { // up to date, say after a hand-run pull and make install: nothing to approve
		if err := u.Close(ctx); err != nil {
			u.logf("swarm update: stale request not closed: %v", err)
		}
	}
	if ready != nil {
		switch err := u.Open(ctx, *ready); {
		case errors.Is(err, ErrUpdateDeclined): // the user sent this sha back: say nothing until origin/main moves on
		case err != nil:
			u.logf("swarm update: request not opened: %v", err)
			st.Warn = "The update request could not be opened: " + err.Error()
		default:
			st.Ready = ready
			if st.Notified != ready.SHA {
				u.Notify(ctx, *ready)
				st.Notified = ready.SHA
			}
		}
	}
	if err := writeSelfUpdateState(u.Cfg.Home, st); err != nil {
		u.logf("swarm update: state not saved: %v", err)
	}
}

// check is the update in dir that can be applied, or a reason it can't be offered. Both are
// empty when dir is up to date.
func (u *SelfUpdater) check(ctx context.Context, dir string) (*UpdateInfo, string) {
	git := func(args ...string) (string, error) {
		out, err := u.Run(ctx, "git", append([]string{"-C", dir}, args...)...)
		return strings.TrimSpace(string(out)), err
	}
	if _, err := git("fetch", "--quiet", "origin"); err != nil {
		return nil, fmt.Sprintf("Could not fetch origin in %s: %v", dir, err)
	}
	counts, err := git("rev-list", "--left-right", "--count", "HEAD...origin/main")
	if err != nil {
		return nil, fmt.Sprintf("Could not compare %s with origin/main: %v", dir, err)
	}
	var local, behind int
	if f := strings.Fields(counts); len(f) == 2 {
		local, _ = strconv.Atoi(f[0])
		behind, _ = strconv.Atoi(f[1])
	}
	if behind == 0 {
		return nil, ""
	}
	if branch, _ := git("symbolic-ref", "--short", "-q", "HEAD"); branch != "main" {
		return nil, fmt.Sprintf("%s is on %q, not main, so Swarm can't fast-forward it.", dir, branch)
	}
	if local > 0 {
		return nil, fmt.Sprintf("%s has %d commit(s) that are not on origin/main, so it can't fast-forward.", dir, local)
	}
	if dirty, err := git("status", "--porcelain", "--untracked-files=no"); err != nil || dirty != "" {
		return nil, fmt.Sprintf("%s has uncommitted changes; commit or discard them to allow an update.", dir)
	}
	sha, err := git("rev-parse", "origin/main")
	if err != nil {
		return nil, fmt.Sprintf("Could not read origin/main in %s: %v", dir, err)
	}
	subject, _ := git("log", "-1", "--format=%s", sha)
	return &UpdateInfo{SHA: sha, Subject: subject}, ""
}

func writeSelfUpdateState(home string, st SelfUpdateState) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(SelfUpdateStatePath(home), append(b, '\n'))
}

func (u *SelfUpdater) logf(format string, args ...any) {
	if u.Log != nil {
		u.Log(format, args...)
	}
}
