package main

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/adapter"
	"github.com/AlexanderTar/swarmrun/internal/db"
	"github.com/AlexanderTar/swarmrun/internal/install"
	"github.com/AlexanderTar/swarmrun/internal/notify"
	"github.com/AlexanderTar/swarmrun/internal/runtime"
)

func TestPluginUpdaterRunsOnlyInTheProductionDaemon(t *testing.T) {
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "swarm.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	for name, tc := range map[string]struct {
		env  map[string]string
		runs bool
	}{
		"test, e2e or make dev daemon": {map[string]string{}, false},
		"scratch usage switch only":    {map[string]string{"SWARM_USAGE": "live"}, false},
		"scripts/e2e.sh daemon":        {map[string]string{"SWARM_TMUX_SOCKET": "swarm-e2e"}, false},
		"test daemon socket":           {map[string]string{"SWARM_TMUX_SOCKET": "swarm-test-123"}, false},
		"installed service":            {map[string]string{"SWARM_TMUX_SOCKET": "swarm", "SWARM_USAGE": "live"}, true},
	} {
		t.Run(name, func(t *testing.T) {
			got := pluginUpdaterFor(env(tc.env), t.TempDir(), t.TempDir(), d, nil, t.Logf)
			if (got != nil) != tc.runs {
				t.Fatalf("loop started = %v, want %v", got != nil, tc.runs)
			}
		})
	}
}

func TestDaemonOpenedByATestStartsNoPluginLoop(t *testing.T) {
	t.Setenv("SWARM_TMUX_SOCKET", "")
	dm, err := openDaemon(context.Background(), daemonConfig{UserHome: t.TempDir(), Home: t.TempDir(),
		ScanRoot: t.TempDir(), Embedder: offlineEmb{}, Log: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	defer dm.db.Close()
	if dm.pluginUpdate != nil {
		t.Fatal("a daemon without the production environment must not update plugins")
	}
}

func TestLiveKindIsTrueOnlyWhileAnAgentOfThatKindRuns(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "swarm.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	rows := []string{
		`INSERT INTO items (id, key, type, root_id, title, status, created_at, updated_at) VALUES ('itm_1', 'EPIC-1', 'epic', 'itm_1', 'e', 'in_progress', 1, 2)`,
	}
	for i, c := range []struct{ kind, state string }{
		{"claude", "running"}, {"codex", "completed"}, {"cursor", "paused"}, {"muse", "spawning"},
	} {
		id := string(rune('a' + i))
		rows = append(rows,
			`INSERT INTO agents (id, name, kind, model, role, item_id, root_item_id, brief, state, created_at) VALUES ('agt_`+id+`', 'n`+id+`', '`+c.kind+`', 'm', 'coder', 'itm_1', 'itm_1', 'b', 'active', 3)`,
			`INSERT INTO sessions (id, agent_id, attempt, generation, token_hash, tmux_name, cwd, state, cwd_kind, started_at) VALUES ('ses_`+id+`', 'agt_`+id+`', 1, 1, 'h`+id+`', 't', '/', '`+c.state+`', 'neutral', 4)`)
	}
	for _, q := range rows {
		if _, err := d.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	for k, want := range map[install.Kind]bool{
		install.KindClaude: true, install.KindCodex: false, install.KindCursor: false,
		install.KindMuse: true, install.KindAgy: false, install.KindGrok: false,
	} {
		if got := liveKind(ctx, d, t.TempDir(), k); got != want {
			t.Errorf("liveKind(%s) = %v, want %v", k, got, want)
		}
	}
}

// A codex agent started before snapshots existed still reads ~/.codex/plugins
// through a link, so the update must wait for it; one on a snapshot never does.
func TestLiveKindCodexOnlyCountsAgentsStillReadingTheSharedPlugins(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	d, err := db.Open(ctx, filepath.Join(home, "swarm.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	rows := []string{`INSERT INTO items (id, key, type, root_id, title, status, created_at, updated_at) VALUES ('itm_1', 'EPIC-1', 'epic', 'itm_1', 'e', 'in_progress', 1, 2)`}
	for _, id := range []string{"snap", "link"} {
		rows = append(rows,
			`INSERT INTO agents (id, name, kind, model, role, item_id, root_item_id, brief, state, created_at) VALUES ('agt_`+id+`', 'n`+id+`', 'codex', 'm', 'coder', 'itm_1', 'itm_1', 'b', 'active', 3)`,
			`INSERT INTO sessions (id, agent_id, attempt, generation, token_hash, tmux_name, cwd, state, cwd_kind, started_at) VALUES ('ses_`+id+`', 'agt_`+id+`', 1, 1, 'h`+id+`', 't', '/', 'running', 'neutral', 4)`)
	}
	for _, q := range rows {
		if _, err := d.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	shared := t.TempDir()
	snapHome := adapter.CodexHomeDir(home, "agt_snap")
	linkHome := adapter.CodexHomeDir(home, "agt_link")
	for _, h := range []string{snapHome, linkHome} {
		if err := os.MkdirAll(h, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(snapHome, "plugins"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(shared, filepath.Join(linkHome, "plugins")); err != nil {
		t.Fatal(err)
	}
	if !liveKind(ctx, d, home, install.KindCodex) {
		t.Fatal("a codex agent reading the shared plugins is not live for the update")
	}
	if _, err := d.ExecContext(ctx, `UPDATE sessions SET state = 'completed' WHERE id = 'ses_link'`); err != nil {
		t.Fatal(err)
	}
	if liveKind(ctx, d, home, install.KindCodex) {
		t.Fatal("a codex agent on its own plugin snapshot held the update back")
	}
}

func TestSelfUpdateOpensTheNeedsYouRequestAndNotifiesAboutIt(t *testing.T) {
	ctx := context.Background()
	t.Setenv("SWARM_TMUX_SOCKET", "")
	dm, err := openDaemon(ctx, daemonConfig{UserHome: t.TempDir(), Home: t.TempDir(),
		ScanRoot: t.TempDir(), Embedder: offlineEmb{}, Log: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	defer dm.db.Close()
	nt := &notify.Service{DB: dm.db, Events: dm.ev, Now: time.Now, Log: t.Logf}
	u := selfUpdaterFor(install.Config{Home: t.TempDir()}, dm.rt, nt, t.Logf)
	info := install.UpdateInfo{SHA: "0123456789abcdef", Subject: "add the updater"}

	if err := u.Open(ctx, info); err != nil {
		t.Fatal(err)
	}
	if err := u.Open(ctx, info); err != nil {
		t.Fatal(err)
	}
	u.Notify(ctx, info)

	var open int
	if err := dm.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM requests WHERE kind = 'swarm_update' AND state = 'open' AND item_id IS NULL`).Scan(&open); err != nil || open != 1 {
		t.Fatalf("open swarm_update requests = %d, %v; want exactly one with no item", open, err)
	}
	got, err := nt.List(ctx, false, 10)
	if err != nil || len(got) != 1 || !strings.Contains(got[0].Body, "add the updater") || got[0].RequestID == "" {
		t.Fatalf("notifications = %+v, %v; want one that names the change and points at the request", got, err)
	}
}

func TestSelfUpdateWiringClosesTheRequestAndHonoursANo(t *testing.T) {
	ctx := context.Background()
	t.Setenv("SWARM_TMUX_SOCKET", "")
	dm, err := openDaemon(ctx, daemonConfig{UserHome: t.TempDir(), Home: t.TempDir(),
		ScanRoot: t.TempDir(), Embedder: offlineEmb{}, Log: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	defer dm.db.Close()
	dm.rt.RegisterRequestHandler(runtime.KindSwarmUpdate, func(context.Context, *sql.Tx, runtime.Request, runtime.RequestDecision) error { return nil })
	nt := &notify.Service{DB: dm.db, Events: dm.ev, Now: time.Now, Log: t.Logf}
	u := selfUpdaterFor(install.Config{Home: t.TempDir()}, dm.rt, nt, t.Logf)
	open := func() (n int) {
		_ = dm.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM requests WHERE kind = 'swarm_update' AND state = 'open'`).Scan(&n)
		return n
	}

	first := install.UpdateInfo{SHA: "aaaaaaa1111", Subject: "first"}
	if err := u.Open(ctx, first); err != nil || open() != 1 {
		t.Fatalf("open err = %v, %d open; want one request", err, open())
	}
	if err := u.Close(ctx); err != nil || open() != 0 {
		t.Fatalf("close err = %v, %d open; want the request withdrawn once the checkout is current", err, open())
	}

	if err := u.Open(ctx, first); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := dm.db.QueryRowContext(ctx, `SELECT id FROM requests WHERE kind = 'swarm_update' AND state = 'open'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := dm.rt.RequestChanges(ctx, id, "not now", "board"); err != nil {
		t.Fatal(err)
	}
	if err := u.Open(ctx, first); !errors.Is(err, install.ErrUpdateDeclined) || open() != 0 {
		t.Fatalf("open err = %v, %d open; want the declined sha left alone", err, open())
	}
	if err := u.Open(ctx, install.UpdateInfo{SHA: "bbbbbbb2222", Subject: "second"}); err != nil || open() != 1 {
		t.Fatalf("open err = %v, %d open; want a request for the next sha", err, open())
	}
}
