package install

import (
	"context"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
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

	kinds map[Kind]*kindUpdate
}

// kindUpdate is what the loop remembers about one kind between passes.
type kindUpdate struct {
	Failures int       // consecutive failed passes
	Next     time.Time // no attempt before this (backoff); zero when not backing off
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
	if u.kinds == nil {
		u.kinds = map[Kind]*kindUpdate{}
	}
	now := u.Now()
	var due []Kind
	for _, k := range u.Installed(ctx) {
		// A backoff of an hour must not skip a tick that the jitter made early.
		if st := u.kinds[k]; st == nil || !now.Add(PluginUpdateJitter).Before(st.Next) {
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
	u.record(now, due, u.Update(ctx, due, u.Live))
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

// record folds one pass's results into each kind's backoff.
func (u *PluginUpdater) record(now time.Time, due []Kind, results []PluginResult) {
	for _, k := range due {
		st := u.kinds[k]
		if st == nil {
			st = &kindUpdate{}
			u.kinds[k] = st
		}
		failed := slices.ContainsFunc(results, func(r PluginResult) bool { return r.Kind == k && r.Err != nil })
		if !failed {
			*st = kindUpdate{} // success, or a deferral, which is retried next tick without backoff
			continue
		}
		st.Failures++
		st.Next = now.Add(min(pluginBackoffBase<<min(st.Failures-1, 10), pluginBackoffMax))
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
