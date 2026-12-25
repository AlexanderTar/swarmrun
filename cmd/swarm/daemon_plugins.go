package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/adapter"
	"github.com/AlexanderTar/swarmrun/internal/db"
	"github.com/AlexanderTar/swarmrun/internal/execx"
	"github.com/AlexanderTar/swarmrun/internal/install"
	"github.com/AlexanderTar/swarmrun/internal/notify"
	"github.com/AlexanderTar/swarmrun/internal/runtime"
)

// installedDaemon reports whether this is the installed service: the launchd plist and the
// systemd unit set SWARM_TMUX_SOCKET=swarm, the production socket. A non-empty socket is not
// enough, since scripts/e2e.sh uses swarm-e2e and tests use swarm-test-<pid>.
func installedDaemon(getenv func(string) string) bool {
	return getenv("SWARM_TMUX_SOCKET") == "swarm"
}

// pluginUpdaterFor is the hourly plugin updater's loop, or nil. Only the
// installed daemon runs it, so a daemon started by a test, scripts/e2e.sh or
// `make dev` never updates the machine's plugins.
func pluginUpdaterFor(getenv func(string) string, home, userHome string, d *db.DB, su *install.SelfUpdater, log logf) func(context.Context) {
	if !installedDaemon(getenv) {
		return nil
	}
	cfg := install.Config{UserHome: userHome, Home: home}
	return func(ctx context.Context) {
		p := install.Plugins{Cfg: cfg, Run: execx.RunFor(120 * time.Second),
			HTTP: &http.Client{Timeout: 30 * time.Second}, MarketplaceURL: install.MarketplaceURL}
		if f, err := os.OpenFile(cfg.Logs("install.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
			defer f.Close()
			p.Log = f
		} else {
			log("plugin updates: install.log: %v", err)
		}
		u := &install.PluginUpdater{Home: home, Installed: install.InstalledKinds(exec.LookPath),
			Update: p.Update, Live: func(k install.Kind) bool { return liveKind(ctx, d, home, k) },
			Versions: p.Versions, Now: time.Now, Log: log,
			AfterPass: su.Pass}
		u.Loop(ctx)
	}
}

// selfUpdaterFor is the hourly check for a newer Swarm on origin/main, wired to the Needs-you
// request and the notification. It runs in the same production-only pass as the plugin updates.
func selfUpdaterFor(cfg install.Config, rt *runtime.Store, nt *notify.Service, log logf) *install.SelfUpdater {
	var reqID string
	return &install.SelfUpdater{Cfg: cfg, Run: execx.RunFor(120 * time.Second), Now: time.Now, Log: log,
		Open: func(ctx context.Context, u install.UpdateInfo) (err error) {
			reqID, err = rt.EnsureSwarmUpdateRequest(ctx, u.SHA, u.Subject)
			if errors.Is(err, runtime.ErrSwarmUpdateDeclined) {
				return install.ErrUpdateDeclined
			}
			return err
		},
		Close: rt.CloseSwarmUpdateRequests,
		Notify: func(ctx context.Context, u install.UpdateInfo) {
			if err := nt.Raise(ctx, nil, runtime.NotifyInput{Kind: "swarm.update_ready", RequestID: reqID,
				Args: map[string]string{"subject": u.Subject}}); err != nil {
				log("swarm update: notification: %v", err)
			}
		},
		NotifyFailed: func(ctx context.Context, run install.SelfUpdateRun) {
			detail := fmt.Sprintf("The update stopped at the %s step: %s", run.Failed, run.Error)
			if run.Failed == "pull" || run.Failed == "build" {
				detail = fmt.Sprintf("The update stopped at the %s step; the installed Swarm is unchanged. %s", run.Failed, run.Error)
			}
			if err := nt.Raise(ctx, nil, runtime.NotifyInput{Kind: "swarm.update_failed", Args: map[string]string{"detail": detail}}); err != nil {
				log("swarm update: failure notification: %v", err)
			}
		}}
}

// updateConfig is the install configuration the self-update needs from a running daemon: the
// service manager, the daemon's PATH (the fallback when none was recorded) and the user.
func updateConfig(getenv func(string) string, home, userHome string) install.Config {
	cfg := install.Config{Home: home, UserHome: userHome, User: getenv("USER"), Path: install.LaunchPath(getenv("PATH"), userHome)}
	if goos == "linux" {
		cfg.Manager = install.Systemd
		cfg.Path = install.LinuxPath(cfg.Path, dirExists)
	}
	return cfg
}

// liveKind reports whether an agent of kind k has a session that is starting,
// running or stopping and reads plugin files an update of k would rewrite. A
// codex agent reads its own snapshot (internal/adapter), so only one launched
// before snapshots existed, whose plugins are still a link to ~/.codex/plugins,
// counts.
func liveKind(ctx context.Context, d *db.DB, home string, k install.Kind) bool {
	marks := make([]string, len(runtime.LiveStates))
	args := []any{string(k)}
	for i, s := range runtime.LiveStates {
		marks[i] = "?"
		args = append(args, string(s))
	}
	rows, err := d.QueryContext(ctx, `SELECT DISTINCT a.id FROM sessions s JOIN agents a ON a.id = s.agent_id
		WHERE a.kind = ? AND s.state IN (`+strings.Join(marks, ",")+`)`, args...)
	if err != nil {
		return true // when unsure, treat the kind as live and defer
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return true
		}
		if k != install.KindCodex {
			return true
		}
		if fi, err := os.Lstat(filepath.Join(adapter.CodexHomeDir(home, id), "plugins")); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			return true
		}
	}
	return rows.Err() != nil
}
