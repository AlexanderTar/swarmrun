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
	Declined  *UpdateInfo `json:"declined,omitempty"` // origin/main is ahead, but the user sent this sha back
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
// ahead of the installed build and the checkout is on main, clean and fast-forwardable. Anything
// else that stops an update is a WARN reason in the state file, never a request.
func (u *SelfUpdater) Pass(ctx context.Context) {
	u.ReportRun(ctx) // a failure the daemon missed because it restarted
	st := ReadSelfUpdateState(u.Cfg.Home)
	st.CheckedAt = u.Now()
	st.Ready, st.Declined, st.Warn = nil, nil, ""
	ready, warn, blocked := u.check(ctx, u.Cfg.ReadSource())
	st.Warn = warn
	// Nothing left to approve: up to date, say after a hand-run pull and make install, or the
	// checkout can no longer be updated. A failed fetch says nothing, so it keeps the request.
	if ready == nil && (warn == "" || blocked) && u.Close != nil {
		if err := u.Close(ctx); err != nil {
			u.logf("swarm update: stale request not closed: %v", err)
		}
	}
	if ready != nil {
		switch err := u.Open(ctx, *ready); {
		case errors.Is(err, ErrUpdateDeclined): // the user sent this sha back: ask again only once origin/main moves on
			st.Declined = ready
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

// check is the update that can be applied in the source checkout, or a reason it can't be
// offered. Both are empty when the installed build is current. blocked is true when the reason
// is the checkout's own state (off main, diverged, dirty), which an open request can't survive,
// and false when the check was just inconclusive (a failed fetch).
//
// "Current" means the installed build matches origin/main, not that the checkout does: a pull
// whose build then failed leaves the checkout at origin/main with the old Swarm installed. An
// install that recorded no commit falls back to the checkout's HEAD.
func (u *SelfUpdater) check(ctx context.Context, src Source) (ready *UpdateInfo, warn string, blocked bool) {
	dir := src.Checkout
	git := func(args ...string) (string, error) {
		out, err := u.Run(ctx, "git", append([]string{"-C", dir}, args...)...)
		return strings.TrimSpace(string(out)), err
	}
	if _, err := git("fetch", "--quiet", "origin"); err != nil {
		return nil, fmt.Sprintf("Could not fetch origin in %s: %v", dir, err), false
	}
	installed := src.Installed
	if installed == "" {
		var err error
		if installed, err = git("rev-parse", "HEAD"); err != nil {
			return nil, fmt.Sprintf("Could not compare %s with origin/main: %v", dir, err), false
		}
	}
	// An installed commit the checkout no longer has (force-pushed away) counts as behind.
	behindCount, err := git("rev-list", "--count", installed+"..origin/main")
	behind, _ := strconv.Atoi(behindCount)
	if err != nil {
		behind = 1
	}
	if behind == 0 {
		return nil, "", false
	}
	localCount, err := git("rev-list", "--count", "origin/main..HEAD")
	if err != nil {
		return nil, fmt.Sprintf("Could not compare %s with origin/main: %v", dir, err), false
	}
	local, _ := strconv.Atoi(localCount)
	if branch, _ := git("symbolic-ref", "--short", "-q", "HEAD"); branch != "main" {
		return nil, fmt.Sprintf("%s is on %q, not main, so Swarm can't fast-forward it.", dir, branch), true
	}
	if local > 0 {
		return nil, fmt.Sprintf("%s has %d commit(s) that are not on origin/main, so it can't fast-forward.", dir, local), true
	}
	if dirty, err := git("status", "--porcelain", "--untracked-files=no"); err != nil || dirty != "" {
		return nil, fmt.Sprintf("%s has uncommitted changes; commit or discard them to allow an update.", dir), true
	}
	sha, err := git("rev-parse", "origin/main")
	if err != nil {
		return nil, fmt.Sprintf("Could not read origin/main in %s: %v", dir, err), false
	}
	subject, _ := git("log", "-1", "--format=%s", sha)
	return &UpdateInfo{SHA: sha, Subject: subject}, "", false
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
