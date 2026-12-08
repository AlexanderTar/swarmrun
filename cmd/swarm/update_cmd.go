package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/execx"
	"github.com/AlexanderTar/swarmrun/internal/install"
	"github.com/AlexanderTar/swarmrun/internal/items"
	"github.com/AlexanderTar/swarmrun/internal/runtime"
)

// staleRun is how long a run may stay "running" before a new update may replace it: the helper
// takes minutes, so an older one died (the machine slept, or the helper was killed).
const staleRun = 2 * time.Hour

// updateApply is what `swarm update --apply` runs; tests replace it so no test builds or installs.
var updateApply = func(ctx context.Context, cfg install.Config) error {
	return install.SelfUpdateApply{Cfg: cfg, Run: install.RunStep, Now: time.Now}.Do(ctx)
}

// updateRemoveJob removes the helper's own launchd job when `swarm update --apply` is over; tests
// replace it so no test touches launchd.
var updateRemoveJob = func(ctx context.Context, cfg install.Config) { cfg.RemoveSelfUpdateHelper(ctx, execx.Run) }

// cmdUpdate is the Swarm self-update's own command: --check-env shows what the update helper can
// find, --apply is the helper itself (started by approving the update request, never by hand).
func cmdUpdate(args []string, stdout, stderr io.Writer) int {
	fs, home, _ := flags("update", stderr, false)
	checkEnv := fs.Bool("check-env", false, "show the build tools and signing identity the update helper finds")
	apply := fs.Bool("apply", false, "run the update helper: pull, build, install, restart (started by approving the update request)")
	if code, done := parse(fs, args); done {
		return code
	}
	if *checkEnv == *apply {
		fmt.Fprintln(stderr, "swarm: pass --check-env or --apply")
		return 2
	}
	cfg, err := newConfig(*home)
	if err != nil {
		return fail(stderr, err)
	}
	if *apply {
		err := updateApply(context.Background(), cfg)
		code := 0
		if err != nil {
			code = fail(stderr, err)
		}
		updateRemoveJob(context.Background(), cfg) // last: on launchd this stops the process
		return code
	}
	code := 0
	for _, c := range cfg.CheckSelfUpdateEnv(context.Background(), execx.Run) {
		mark := "✓"
		if !c.OK {
			mark, code = "✗", 1
		}
		fmt.Fprintf(stdout, "%s %s: %s\n", mark, c.Name, c.Detail)
	}
	return code
}

// swarmUpdateHandler carries out the user's decision on a swarm_update request. Approving marks
// the run as started, starts the detached helper and watches it; if the helper cannot start the
// error leaves the request open to approve again. enabled is false outside the installed daemon,
// which never starts the real helper.
func swarmUpdateHandler(cfg install.Config, enabled bool, start func(context.Context) error, watch func(), now func() time.Time) runtime.RequestHandler {
	return func(ctx context.Context, _ *sql.Tx, req runtime.Request, d runtime.RequestDecision) error {
		if d.State != "approved" {
			return nil // sent back: nothing to do, the next new sha asks again
		}
		if !enabled {
			return &items.Error{Code: items.CodeBadRequest, Message: "A Swarm update only runs in the installed daemon."}
		}
		if run, ok := install.ReadSelfUpdateRun(cfg.Home); ok && run.State == install.RunRunning && now().Sub(run.StartedAt) < staleRun {
			return &items.Error{Code: items.CodeConflict, Message: "A Swarm update is already running."}
		}
		var bound struct{ SHA string }
		_ = json.Unmarshal(req.Binding, &bound)
		if err := install.BeginSelfUpdateRun(cfg.Home, bound.SHA, now()); err != nil {
			return err
		}
		if err := start(ctx); err != nil {
			install.FailSelfUpdateRun(cfg.Home, bound.SHA, "start", err, now())
			return err
		}
		go watch()
		return nil
	}
}
