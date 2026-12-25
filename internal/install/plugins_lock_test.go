package install

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// An update rewrites a plugin in two steps; a launch that reads in between
// would load half of it. The test stands in for the update: it holds the lock,
// writes half the plugin, and finishes the update the first time the launch has
// to wait.
func TestLaunchDuringAnUpdateWaitsThenSeesTheCompleteNewCopy(t *testing.T) {
	home := t.TempDir()
	plugin := filepath.Join(home, "plugin.txt")
	endUpdate, err := TryLockPlugins(home)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(plugin, []byte("new-half"), 0o644)
	waits := 0
	release, err := LockPluginsShared(context.Background(), home, 10*time.Minute, func(context.Context, time.Duration) bool {
		waits++
		os.WriteFile(plugin, []byte("new-half new-other-half"), 0o644)
		endUpdate()
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if waits == 0 {
		t.Fatal("the launch did not wait for the running update")
	}
	if got, _ := os.ReadFile(plugin); string(got) != "new-half new-other-half" {
		t.Fatalf("the launch read %q, want the complete new copy", got)
	}
}

func TestLaunchesHoldThePluginsTogether(t *testing.T) {
	home := t.TempDir()
	r1, err := LockPluginsShared(context.Background(), home, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := LockPluginsShared(context.Background(), home, 0, nil)
	if err != nil {
		t.Fatalf("a second launch could not take the lock beside the first: %v", err)
	}
	r2()
	if _, err := TryLockPlugins(home); !errors.Is(err, ErrPluginsBusy) {
		t.Fatalf("an update took the lock while a launch still held it: %v", err)
	}
	r1()
	release, err := TryLockPlugins(home)
	if err != nil {
		t.Fatalf("the lock stayed held after every launch let go: %v", err)
	}
	release()
}

func TestLaunchGivesUpWaitingOnAnUpdateAfterTheLimit(t *testing.T) {
	home := t.TempDir()
	endUpdate, _ := TryLockPlugins(home)
	defer endUpdate()
	var waited time.Duration
	_, err := LockPluginsShared(context.Background(), home, time.Minute, func(_ context.Context, d time.Duration) bool {
		waited += d
		return true
	})
	if !errors.Is(err, ErrPluginsBusy) {
		t.Fatalf("err = %v, want ErrPluginsBusy once the limit passed", err)
	}
	if waited < time.Minute {
		t.Fatalf("gave up after %v, want to wait the whole minute", waited)
	}
}

func TestUpdateWaitsOutALaunchWindowThenRuns(t *testing.T) {
	r := newLoopRig(t, 1)
	launchDone, err := LockPluginsShared(context.Background(), r.u.Home, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	wait := r.u.Wait
	r.u.Wait = func(ctx context.Context, d time.Duration) bool {
		if r.now.Sub(time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)) >= 3*time.Minute && launchDone != nil {
			launchDone() // the launch's first hook arrived
			launchDone = nil
		}
		return wait(ctx, d)
	}
	r.u.Loop(r.ctx)
	if len(r.calls) != 1 {
		t.Fatalf("updates = %d, want the pass to run once the launch was over", len(r.calls))
	}
	if at := r.calls[0].at.Sub(time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)); at >= time.Hour {
		t.Fatalf("the update ran at +%v: it skipped its tick instead of waiting out the launch window", at)
	}
}

func TestUpdateSkipsItsTickWhenALaunchOutlastsTheWindow(t *testing.T) {
	r := newLoopRig(t, 1)
	launch, err := LockPluginsShared(context.Background(), r.u.Home, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.u.Pass(r.ctx)
	if len(r.calls) != 0 {
		t.Fatal("the update ran under a launch that still held the plugins")
	}
	if r.waitedTotal() < PluginLaunchWindow {
		t.Fatalf("the pass gave up after waiting %v, want the full launch window", r.waitedTotal())
	}
	launch()
}
