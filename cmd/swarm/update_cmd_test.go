package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/install"
	"github.com/AlexanderTar/swarmrun/internal/runtime"
)

func TestUpdateCheckEnvPrintsEachToolAndFailsWhenOneIsMissing(t *testing.T) {
	pinGOOS(t, "linux")
	home := t.TempDir()
	tools := t.TempDir()
	for _, n := range []string{"git", "make", "go", "node"} { // no pnpm
		if err := os.WriteFile(filepath.Join(tools, n), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg := install.Config{Home: home}
	if err := cfg.RecordSource(t.TempDir(), tools); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	code := run([]string{"update", "--check-env", "--home", home}, &out, &errOut)
	if code != 1 {
		t.Fatalf("code = %d, want 1 for a missing tool\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), "✓ go: "+filepath.Join(tools, "go")) || !strings.Contains(out.String(), "✗ pnpm: ") {
		t.Fatalf("output = %q, want a ✓ line for go and a ✗ line for pnpm", out.String())
	}
}

func TestUpdateApplyRunsTheHelperAndReportsItsFailure(t *testing.T) {
	saved := updateApply
	t.Cleanup(func() { updateApply = saved })
	home := t.TempDir()
	var got install.Config
	updateApply = func(_ context.Context, cfg install.Config) error { got = cfg; return nil }
	if code := run([]string{"update", "--apply", "--home", home}, &bytes.Buffer{}, &bytes.Buffer{}); code != 0 || got.Home != home {
		t.Fatalf("code = %d, helper config home = %q, want 0 and %q", code, got.Home, home)
	}
	updateApply = func(context.Context, install.Config) error { return errors.New("pull: exit status 1") }
	var errOut bytes.Buffer
	if code := run([]string{"update", "--apply", "--home", home}, &bytes.Buffer{}, &errOut); code != 1 || !strings.Contains(errOut.String(), "pull") {
		t.Fatalf("code = %d stderr = %q, want a failure that names the step", code, errOut.String())
	}
}

func TestUpdateApplyRemovesItsOwnJobWhateverTheResult(t *testing.T) {
	savedApply, savedRemove := updateApply, updateRemoveJob
	t.Cleanup(func() { updateApply, updateRemoveJob = savedApply, savedRemove })
	for name, applyErr := range map[string]error{"success": nil, "failure": errors.New("build: exit status 2")} {
		t.Run(name, func(t *testing.T) {
			var order []string
			updateApply = func(context.Context, install.Config) error { order = append(order, "apply"); return applyErr }
			updateRemoveJob = func(context.Context, install.Config) { order = append(order, "remove") }
			run([]string{"update", "--apply", "--home", t.TempDir()}, &bytes.Buffer{}, &bytes.Buffer{})
			if strings.Join(order, ",") != "apply,remove" {
				t.Fatalf("order = %v, want the helper to remove its launchd job after the run so launchd does not relaunch it", order)
			}
		})
	}
}

func TestUpdateNeedsAMode(t *testing.T) {
	if code := run([]string{"update", "--home", t.TempDir()}, &bytes.Buffer{}, &bytes.Buffer{}); code != 2 {
		t.Fatalf("code = %d, want 2", code)
	}
}

// handlerRig registers the swarm_update handler on a daemon store with a fake helper starter.
type handlerRig struct {
	dm       *daemon
	cfg      install.Config
	started  int
	startErr error
	watched  chan struct{}
	enabled  bool
}

func newHandlerRig(t *testing.T) *handlerRig {
	t.Helper()
	t.Setenv("SWARM_TMUX_SOCKET", "")
	home := t.TempDir()
	dm, err := openDaemon(context.Background(), daemonConfig{UserHome: t.TempDir(), Home: home,
		ScanRoot: t.TempDir(), Embedder: offlineEmb{}, Log: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dm.db.Close() })
	r := &handlerRig{dm: dm, cfg: install.Config{Home: home}, watched: make(chan struct{}, 1), enabled: true}
	dm.rt.RegisterRequestHandler(runtime.KindSwarmUpdate, swarmUpdateHandler(r.cfg, r.enabled,
		func(context.Context) error { r.started++; return r.startErr },
		func() { r.watched <- struct{}{} }, time.Now))
	return r
}

func (r *handlerRig) openRequest(t *testing.T) string {
	t.Helper()
	id, err := r.dm.rt.EnsureSwarmUpdateRequest(context.Background(), "0123456789abcdef", "add the updater")
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestApprovingASwarmUpdateStartsTheHelperAndWatchesIt(t *testing.T) {
	r := newHandlerRig(t)
	ctx := context.Background()
	id := r.openRequest(t)
	got, err := r.dm.rt.Approve(ctx, id, runtime.ApproveInput{Via: "board"})
	if err != nil || got.State != "approved" {
		t.Fatalf("approve = %+v, %v", got, err)
	}
	if r.started != 1 {
		t.Fatalf("helper started %d times, want 1", r.started)
	}
	if run, ok := install.ReadSelfUpdateRun(r.cfg.Home); !ok || run.State != install.RunRunning || run.SHA != "0123456789abcdef" {
		t.Fatalf("run = %+v, %v; want a running run for the approved sha", run, ok)
	}
	select {
	case <-r.watched:
	case <-time.After(5 * time.Second):
		t.Fatal("nothing watched the helper, so a failure would go unannounced")
	}
}

func TestSwarmUpdateStaysOpenWhenTheHelperCannotStart(t *testing.T) {
	r := newHandlerRig(t)
	ctx := context.Background()
	r.startErr = errors.New("launchctl submit: Bootstrap failed")
	id := r.openRequest(t)
	if _, err := r.dm.rt.Approve(ctx, id, runtime.ApproveInput{Via: "board"}); err == nil || !strings.Contains(err.Error(), "Bootstrap failed") {
		t.Fatalf("approve err = %v, want the start error", err)
	}
	if req, _ := r.dm.rt.RequestByID(ctx, id); req.State != "open" {
		t.Fatalf("state = %s, want open so the user can try again", req.State)
	}
	if run, _ := install.ReadSelfUpdateRun(r.cfg.Home); run.State != install.RunFailed {
		t.Fatalf("run = %+v, want the failed start recorded for doctor", run)
	}
	r.startErr = nil
	if _, err := r.dm.rt.Approve(ctx, id, runtime.ApproveInput{Via: "board"}); err != nil || r.started != 2 {
		t.Fatalf("second approve: %v, started %d", err, r.started)
	}
}

func TestSwarmUpdateIsRefusedWhileAnUpdateRunsAndOutsideTheInstalledDaemon(t *testing.T) {
	r := newHandlerRig(t)
	ctx := context.Background()
	id := r.openRequest(t)
	if err := install.BeginSelfUpdateRun(r.cfg.Home, "abc", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.dm.rt.Approve(ctx, id, runtime.ApproveInput{Via: "board"}); err == nil || r.started != 0 {
		t.Fatalf("approve err = %v, started %d; want a refusal while a run is in progress", err, r.started)
	}
	// An update that died long ago (the machine slept through it) does not block a new one.
	if err := install.BeginSelfUpdateRun(r.cfg.Home, "abc", time.Now().Add(-3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.dm.rt.Approve(ctx, id, runtime.ApproveInput{Via: "board"}); err != nil || r.started != 1 {
		t.Fatalf("approve err = %v, started %d; want a stale run to be replaced", err, r.started)
	}

	// A daemon that is not the installed one never starts the real helper.
	t2 := newHandlerRig(t)
	t2.dm.rt.RegisterRequestHandler(runtime.KindSwarmUpdate, swarmUpdateHandler(t2.cfg, false,
		func(context.Context) error { t2.started++; return nil }, func() {}, time.Now))
	id2 := t2.openRequest(t)
	if _, err := t2.dm.rt.Approve(ctx, id2, runtime.ApproveInput{Via: "board"}); err == nil || t2.started != 0 {
		t.Fatalf("approve err = %v, started %d; want a refusal outside the installed daemon", err, t2.started)
	}
}

func TestSendingASwarmUpdateBackStartsNothing(t *testing.T) {
	r := newHandlerRig(t)
	id := r.openRequest(t)
	got, err := r.dm.rt.RequestChanges(context.Background(), id, "not today", "board")
	if err != nil || got.State != "changes_requested" || r.started != 0 {
		t.Fatalf("state = %s, err = %v, started %d", got.State, err, r.started)
	}
}

// scripts/e2e.sh sets SWARM_TMUX_SOCKET=swarm-e2e, so a non-empty socket is not proof of the
// installed daemon: approving there must never start the real helper.
func TestAnE2EDaemonRefusesToApproveASwarmUpdate(t *testing.T) {
	t.Setenv("SWARM_TMUX_SOCKET", "swarm-e2e")
	home := t.TempDir()
	dm, err := openDaemon(context.Background(), daemonConfig{UserHome: t.TempDir(), Home: home,
		ScanRoot: t.TempDir(), Embedder: offlineEmb{}, Log: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	defer dm.db.Close()
	id, err := dm.rt.EnsureSwarmUpdateRequest(context.Background(), "0123456789abcdef", "add the updater")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dm.rt.Approve(context.Background(), id, runtime.ApproveInput{Via: "board"}); err == nil ||
		!strings.Contains(err.Error(), "installed daemon") {
		t.Fatalf("approve err = %v, want a refusal outside the installed daemon", err)
	}
	if _, ok := install.ReadSelfUpdateRun(home); ok {
		t.Fatal("a self-update run was begun by a daemon that is not the installed one")
	}
}
