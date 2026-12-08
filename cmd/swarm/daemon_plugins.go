package main

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/db"
	"github.com/AlexanderTar/swarmrun/internal/execx"
	"github.com/AlexanderTar/swarmrun/internal/install"
	"github.com/AlexanderTar/swarmrun/internal/runtime"
)

// pluginUpdaterFor is the hourly plugin updater's loop, or nil. Only the
// installed daemon runs it: it opts in the way the production tmux socket does,
// with SWARM_TMUX_SOCKET set by the launchd or systemd unit, so a daemon started
// by a test, scripts/e2e.sh or `make dev` never updates the machine's plugins.
func pluginUpdaterFor(getenv func(string) string, home, userHome string, d *db.DB, log logf) func(context.Context) {
	if getenv("SWARM_TMUX_SOCKET") == "" {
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
			Update: p.Update, Live: func(k install.Kind) bool { return liveKind(ctx, d, k) },
			Versions: p.Versions, Now: time.Now, Log: log}
		u.Loop(ctx)
	}
}

// liveKind reports whether an agent of kind k has a session that is starting,
// running or stopping: one whose plugin files must not change under it.
func liveKind(ctx context.Context, d *db.DB, k install.Kind) bool {
	marks := make([]string, len(runtime.LiveStates))
	args := []any{string(k)}
	for i, s := range runtime.LiveStates {
		marks[i] = "?"
		args = append(args, string(s))
	}
	var n int
	err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions s JOIN agents a ON a.id = s.agent_id
		WHERE a.kind = ? AND s.state IN (`+strings.Join(marks, ",")+`)`, args...).Scan(&n)
	return err != nil || n > 0 // when unsure, treat the kind as live and defer
}
