package main

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/db"
	"github.com/AlexanderTar/swarmrun/internal/install"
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
		"installed service":            {map[string]string{"SWARM_TMUX_SOCKET": "swarm", "SWARM_USAGE": "live"}, true},
	} {
		t.Run(name, func(t *testing.T) {
			got := pluginUpdaterFor(env(tc.env), t.TempDir(), t.TempDir(), d, t.Logf)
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
		if got := liveKind(ctx, d, k); got != want {
			t.Errorf("liveKind(%s) = %v, want %v", k, got, want)
		}
	}
}
