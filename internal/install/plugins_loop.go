package install

import (
	"context"
	"math/rand/v2"
	"strings"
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
	// pluginLockPoll is how often a held plugins.lock is retried.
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

	// AfterPass runs after every pass of the loop, even when no plugin was due or the lock
	// stayed held: the Swarm self-update check shares the production hourly pass.
	AfterPass func(context.Context)

	state PluginUpdateState
	read  bool
}

// Loop runs until ctx ends: a first pass after pluginFirstPass, then one every
// hour with jitter.
func (u *PluginUpdater) Loop(ctx context.Context) {
	d := pluginFirstPass
	for u.wait(ctx, d) {
		u.Pass(ctx)
		if u.AfterPass != nil {
			u.AfterPass(ctx)
		}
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
	release, err := LockPluginsExclusive(ctx, u.Home, PluginLaunchWindow, u.wait)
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
	return sleepCtx(ctx, d)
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
