package install

import (
	"context"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	// pluginFirstPass is how long after the daemon starts the first update runs.
	pluginFirstPass = 2 * time.Minute
	// pluginInterval is the time between passes; PluginUpdateJitter is added up
	// or down so a fleet of daemons does not hit the marketplace together.
	pluginInterval     = time.Hour
	PluginUpdateJitter = 5 * time.Minute
	// pluginBackoffBase doubles with each consecutive failure of a kind, up to
	// pluginBackoffMax.
	pluginBackoffBase = time.Hour
	pluginBackoffMax  = 24 * time.Hour
	// pluginLockPoll is how often a pass retries a held plugins.lock, for up to
	// PluginLaunchWindow plus a poll: a launch holds it shared for that long.
	pluginLockPoll = 5 * time.Second
)

// PluginUpdater is the daemon's hourly plugin update loop.
type PluginUpdater struct {
	Home      string                                                        // cfg.Home: plugins.lock and the state file live here
	Installed func(context.Context) []Kind                                  // the agents on this machine
	Update    func(context.Context, []Kind, func(Kind) bool) []PluginResult // Plugins.Update
	Live      func(Kind) bool                                               // is an agent of the kind running
	Now       func() time.Time
	Wait      func(ctx context.Context, d time.Duration) bool // false once ctx is done; nil sleeps for real
	Jitter    func() time.Duration                            // within ±PluginUpdateJitter; nil is random
	Log       func(format string, args ...any)

	Versions func(context.Context, Kind) map[string]string // installed plugin versions after a pass; nil records none

	state PluginUpdateState
	read  bool
}

// Loop runs until ctx ends: a first pass after pluginFirstPass, then one every
// hour with jitter.
func (u *PluginUpdater) Loop(ctx context.Context) {
	d := pluginFirstPass
	for u.wait(ctx, d) {
		u.Pass(ctx)
		d = pluginInterval + u.jitter()
	}
}

// Pass updates every installed kind that is not backing off, unless
// plugins.lock stays held.
func (u *PluginUpdater) Pass(ctx context.Context) {
	if !u.read {
		u.read = true
		st, err := ReadPluginUpdateState(u.Home)
		if err != nil {
			u.logf("plugin update state unreadable, starting afresh: %v", err)
		}
		u.state = st
	}
	now := u.Now()
	var due []Kind
	for _, k := range u.Installed(ctx) {
		// A backoff of an hour must not skip a tick that the jitter made early.
		if st := u.state.Kinds[k]; st == nil || !now.Add(PluginUpdateJitter).Before(st.NextAttempt) {
			due = append(due, k)
		}
	}
	if len(due) == 0 {
		return
	}
	release, err := u.lock(ctx)
	if err != nil {
		u.logf("plugin update skipped: %v", err)
		return
	}
	defer release()
	u.record(ctx, now, due, u.Update(ctx, due, u.Live))
	if err := WritePluginUpdateState(u.Home, u.state); err != nil {
		u.logf("plugin update state not saved: %v", err)
	}
}

// lock takes plugins.lock exclusively, waiting out a launch window.
func (u *PluginUpdater) lock(ctx context.Context) (func(), error) {
	for waited := time.Duration(0); ; waited += pluginLockPoll {
		release, err := TryLockPlugins(u.Home)
		if !errors.Is(err, ErrPluginsBusy) {
			return release, err
		}
		if waited > PluginLaunchWindow || !u.wait(ctx, pluginLockPoll) {
			return nil, err
		}
	}
}

// record folds one pass's results into each kind's state.
func (u *PluginUpdater) record(ctx context.Context, now time.Time, due []Kind, results []PluginResult) {
	for _, k := range due {
		st := u.state.Kinds[k]
		if st == nil {
			st = &KindUpdateState{}
			u.state.Kinds[k] = st
		}
		st.LastAttempt = now
		var errs []string
		deferred := false
		for _, r := range results {
			if r.Kind != k {
				continue
			}
			deferred = deferred || r.Action == "deferred"
			if r.Err != nil {
				errs = append(errs, r.Err.Error())
			}
		}
		switch {
		case len(errs) > 0:
			st.Failures++
			st.Error = strings.Join(errs, "; ")
			st.NextAttempt = now.Add(min(pluginBackoffBase<<min(st.Failures-1, 10), pluginBackoffMax))
		case deferred: // retried next tick without backoff; a failure's error stays until a success
			st.NextAttempt = time.Time{}
			if st.DeferredSince.IsZero() {
				st.DeferredSince = now
			}
		default:
			st.LastSuccess, st.Failures, st.Error = now, 0, ""
			st.NextAttempt, st.DeferredSince = time.Time{}, time.Time{}
			if u.Versions != nil {
				st.Versions = u.Versions(ctx, k)
			}
		}
	}
}

func (u *PluginUpdater) wait(ctx context.Context, d time.Duration) bool {
	if u.Wait != nil {
		return u.Wait(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func (u *PluginUpdater) jitter() time.Duration {
	if u.Jitter != nil {
		return u.Jitter()
	}
	return rand.N(2*PluginUpdateJitter+1) - PluginUpdateJitter
}

func (u *PluginUpdater) logf(format string, args ...any) {
	if u.Log != nil {
		u.Log(format, args...)
	}
}

// PluginLaunchWindow is how long an agent launch may hold plugins.lock shared
// while it waits for its first hook.
const PluginLaunchWindow = 2 * time.Minute

// ErrPluginsBusy means plugins.lock is held by someone else.
var ErrPluginsBusy = errors.New("plugins.lock is held by a launch or another update")

// TryLockPlugins takes <home>/plugins.lock exclusively without waiting. The
// kernel drops the lock if the holder dies.
func TryLockPlugins(home string) (release func(), err error) {
	return flockPlugins(home, syscall.LOCK_EX|syscall.LOCK_NB)
}

func flockPlugins(home string, how int) (func(), error) {
	f, err := os.OpenFile(filepath.Join(home, "plugins.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), how); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrPluginsBusy
		}
		return nil, err
	}
	return func() { f.Close() }, nil // closing releases the lock
}
