package install

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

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

// LockPluginsShared is a launch's hold on the plugins: it waits out an update
// (which holds the lock exclusively), for at most limit, and any number of
// launches hold it together. wait sleeps between tries; nil sleeps for real.
func LockPluginsShared(ctx context.Context, home string, limit time.Duration, wait func(context.Context, time.Duration) bool) (release func(), err error) {
	return lockPlugins(ctx, home, syscall.LOCK_SH|syscall.LOCK_NB, limit, wait)
}

// LockPluginsExclusive is the hold of an update, or of `swarm install`'s plugin
// step: it waits for every launch and other update, for at most limit.
func LockPluginsExclusive(ctx context.Context, home string, limit time.Duration, wait func(context.Context, time.Duration) bool) (release func(), err error) {
	return lockPlugins(ctx, home, syscall.LOCK_EX|syscall.LOCK_NB, limit, wait)
}

func lockPlugins(ctx context.Context, home string, how int, limit time.Duration, wait func(context.Context, time.Duration) bool) (func(), error) {
	if wait == nil {
		wait = sleepCtx
	}
	for waited := time.Duration(0); ; waited += pluginLockPoll {
		release, err := flockPlugins(home, how)
		if !errors.Is(err, ErrPluginsBusy) {
			return release, err
		}
		if waited >= limit || !wait(ctx, pluginLockPoll) {
			return nil, err
		}
	}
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

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
