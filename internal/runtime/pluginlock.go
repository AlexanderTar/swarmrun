package runtime

import (
	"context"
	"sync"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/install"
)

// pluginLaunchWait is the longest a launch waits for a running plugin update. A
// stuck update must not stop an agent from starting, so after this the launch
// goes ahead without the hold.
const pluginLaunchWait = 10 * time.Minute

// pluginHolds is the plugins.lock hold of each launch that has not had its
// first hook yet.
type pluginHolds struct {
	mu sync.Mutex
	by map[string]func()
}

// holdPluginsForLaunch keeps the hourly plugin update away while this session
// starts: it waits out a running update, then holds plugins.lock shared until
// the session's first hook or install.PluginLaunchWindow, whichever is first.
// An agent therefore never loads a plugin the update is rewriting. It fails
// open: a lock that cannot be taken never blocks a launch.
func (s *Store) holdPluginsForLaunch(ctx context.Context, sessionID string) {
	if s.Home == "" {
		return
	}
	release, err := install.LockPluginsShared(ctx, s.Home, pluginLaunchWait, s.PluginsWait)
	if err != nil {
		s.logf("start session %s: plugins.lock not held: %v", sessionID, err)
		return
	}
	after := s.PluginsAfter
	if after == nil {
		after = func(d time.Duration, f func()) func() { t := time.AfterFunc(d, f); return func() { t.Stop() } }
	}
	var stop func()
	once := sync.OnceFunc(func() {
		if stop != nil {
			stop()
		}
		release()
		s.pluginHolds.mu.Lock()
		delete(s.pluginHolds.by, sessionID)
		s.pluginHolds.mu.Unlock()
	})
	s.pluginHolds.mu.Lock()
	if s.pluginHolds.by == nil {
		s.pluginHolds.by = map[string]func(){}
	}
	s.pluginHolds.by[sessionID] = once
	s.pluginHolds.mu.Unlock()
	stop = after(install.PluginLaunchWindow, once)
}

// releasePluginsForLaunch ends a session's hold: its first hook came, or the
// launch failed.
func (s *Store) releasePluginsForLaunch(sessionID string) {
	s.pluginHolds.mu.Lock()
	release := s.pluginHolds.by[sessionID]
	s.pluginHolds.mu.Unlock()
	if release != nil {
		release()
	}
}
