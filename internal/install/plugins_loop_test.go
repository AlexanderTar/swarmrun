package install

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

// loopRig drives a PluginUpdater on a fake clock. The updater cancels the loop
// after stop calls, so Loop returns without any real sleeping.
type loopRig struct {
	t        *testing.T
	u        *PluginUpdater
	now      time.Time
	waits    []time.Duration
	calls    []updateCall
	script   func(call int, kinds []Kind) []PluginResult
	cancel   context.CancelFunc
	stop     int
	ctx      context.Context
	jitter   time.Duration
	installd []Kind
}

type updateCall struct {
	at    time.Time
	kinds []Kind
}

func newLoopRig(t *testing.T, stop int) *loopRig {
	t.Helper()
	r := &loopRig{t: t, now: time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC), stop: stop,
		installd: []Kind{KindClaude, KindCodex}}
	r.ctx, r.cancel = context.WithCancel(context.Background())
	t.Cleanup(r.cancel)
	r.u = &PluginUpdater{
		Home:      t.TempDir(),
		Installed: func(context.Context) []Kind { return r.installd },
		Update: func(_ context.Context, kinds []Kind, _ func(Kind) bool) []PluginResult {
			r.calls = append(r.calls, updateCall{r.now, slices.Clone(kinds)})
			var out []PluginResult
			if r.script != nil {
				out = r.script(len(r.calls), kinds)
			}
			if len(r.calls) >= r.stop {
				r.cancel()
			}
			return out
		},
		Now: func() time.Time { return r.now },
		Wait: func(ctx context.Context, d time.Duration) bool {
			if ctx.Err() != nil {
				return false
			}
			r.waits = append(r.waits, d)
			r.now = r.now.Add(d)
			return true
		},
		Jitter: func() time.Duration { return r.jitter },
		Log:    func(string, ...any) {},
	}
	return r
}

func (r *loopRig) waitedTotal() time.Duration {
	var t time.Duration
	for _, w := range r.waits {
		t += w
	}
	return t
}

func TestPluginLoopFirstPassTwoMinutesAfterStartThenHourlyWithJitter(t *testing.T) {
	r := newLoopRig(t, 3)
	r.jitter = 4 * time.Minute
	r.u.Loop(r.ctx)
	want := []time.Duration{2 * time.Minute, time.Hour + 4*time.Minute, time.Hour + 4*time.Minute}
	if !slices.Equal(r.waits, want) {
		t.Fatalf("waits before each pass = %v, want %v", r.waits, want)
	}
	if len(r.calls) != 3 {
		t.Fatalf("updates = %d, want 3", len(r.calls))
	}
}

func TestPluginLoopDefaultJitterStaysWithinFiveMinutes(t *testing.T) {
	r := newLoopRig(t, 40)
	r.u.Jitter = nil
	r.u.Loop(r.ctx)
	if len(r.waits) < 40 {
		t.Fatalf("only %d passes ran, want 40", len(r.waits))
	}
	for _, w := range r.waits[1:] {
		if w < time.Hour-5*time.Minute || w > time.Hour+5*time.Minute {
			t.Fatalf("wait %v is outside an hour ±5 minutes", w)
		}
	}
	if slices.Min(r.waits[1:]) == slices.Max(r.waits[1:]) {
		t.Fatalf("the waits never varied: %v", r.waits[1:6])
	}
}

func TestPluginLoopSkipsTickWhileLockHeld(t *testing.T) {
	r := newLoopRig(t, 1)
	start := r.now
	release, err := TryLockPlugins(r.u.Home)
	if err != nil {
		t.Fatal(err)
	}
	// whoever holds the lock lets go 30 minutes in: the first tick (at 2 min)
	// must give up on it, and the next one update
	wait := r.u.Wait
	r.u.Wait = func(ctx context.Context, d time.Duration) bool {
		if release != nil && r.now.Sub(start) > 30*time.Minute {
			release()
			release = nil
		}
		return wait(ctx, d)
	}
	r.u.Loop(r.ctx)
	if len(r.calls) != 1 {
		t.Fatalf("updates = %d, want exactly the one after the lock was freed", len(r.calls))
	}
	if at := r.calls[0].at.Sub(start); at < time.Hour {
		t.Fatalf("updated at +%v although the lock was held through the first tick", at)
	}
}

func TestPluginLoopBacksOffAFailingKindOneTwoFourHoursUpToADay(t *testing.T) {
	r := newLoopRig(t, 8)
	r.installd = []Kind{KindClaude}
	r.script = func(int, []Kind) []PluginResult {
		return []PluginResult{{Kind: KindClaude, Plugin: "superpowers", Action: "update", Err: errors.New("offline")}}
	}
	r.u.Loop(r.ctx)
	var gaps []time.Duration
	for i := 1; i < len(r.calls); i++ {
		gaps = append(gaps, r.calls[i].at.Sub(r.calls[i-1].at).Round(time.Hour))
	}
	want := []time.Duration{1, 2, 4, 8, 16, 24, 24}
	for i := range want {
		want[i] *= time.Hour
	}
	if !slices.Equal(gaps, want) {
		t.Fatalf("time between attempts = %v, want %v", gaps, want)
	}
}

func TestPluginLoopBackoffOfOneKindDoesNotHoldBackTheOthers(t *testing.T) {
	r := newLoopRig(t, 4)
	r.script = func(_ int, kinds []Kind) []PluginResult {
		var out []PluginResult
		for _, k := range kinds {
			res := PluginResult{Kind: k, Plugin: "superpowers", Action: "update"}
			if k == KindClaude {
				res.Err = errors.New("offline")
			}
			out = append(out, res)
		}
		return out
	}
	r.u.Loop(r.ctx)
	got := make([][]Kind, len(r.calls))
	for i, c := range r.calls {
		got[i] = c.kinds
	}
	want := [][]Kind{{KindClaude, KindCodex}, {KindClaude, KindCodex}, {KindCodex}, {KindClaude, KindCodex}}
	if !slices.EqualFunc(got, want, slices.Equal) {
		t.Fatalf("kinds updated per pass = %v, want %v", got, want)
	}
}

func TestPluginLoopRetriesADeferredKindEveryTickWithoutBackingOff(t *testing.T) {
	r := newLoopRig(t, 5)
	r.installd = []Kind{KindCursor}
	r.script = func(call int, _ []Kind) []PluginResult {
		if call < 5 {
			return []PluginResult{{Kind: KindCursor, Action: "deferred"}}
		}
		return []PluginResult{{Kind: KindCursor, Plugin: "superpowers", Action: "update"}}
	}
	r.u.Loop(r.ctx)
	if len(r.calls) != 5 {
		t.Fatalf("updates = %d, want 5 (a pass every tick)", len(r.calls))
	}
	for i := 1; i < len(r.calls); i++ {
		if gap := r.calls[i].at.Sub(r.calls[i-1].at); gap != time.Hour {
			t.Fatalf("pass %d came %v after the previous one; a deferral must wait only for the next hourly tick", i+1, gap)
		}
	}
}

func TestPluginLoopRunsTheAfterPassHookEveryTickEvenWithNothingToUpdate(t *testing.T) {
	r := newLoopRig(t, 99)
	r.installd = nil // no agent with plugins: no plugin update is ever due
	wait := r.u.Wait
	r.u.Wait = func(ctx context.Context, d time.Duration) bool {
		if len(r.waits) == 3 { // the fourth wait ends the loop, so a hook that never runs fails instead of hanging
			return false
		}
		return wait(ctx, d)
	}
	ticks := 0
	r.u.AfterPass = func(context.Context) { ticks++ }
	r.u.Loop(r.ctx)
	if ticks != 3 || len(r.calls) != 0 {
		t.Fatalf("AfterPass ran %d times and Update %d times, want 3 and 0", ticks, len(r.calls))
	}
}
