package install

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func TestDoctorShowsOnePluginUpdateRowPerInstalledKind(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	for _, tc := range []struct {
		name   string
		state  *KindUpdateState // nil: the kind is not in the file
		detail string           // must appear in the row (data from the state, not copy)
	}{
		{"updated an hour ago", &KindUpdateState{LastAttempt: ago(time.Hour), LastSuccess: ago(time.Hour), Versions: map[string]string{"superpowers": "7.0.2"}}, "7.0.2"},
		{"never ran", nil, ""},
		{"file entry with no attempt", &KindUpdateState{}, ""},
		{"last success is over a day old", &KindUpdateState{LastAttempt: ago(time.Hour), LastSuccess: ago(25 * time.Hour)}, ""},
		{"last attempt failed", &KindUpdateState{LastAttempt: ago(time.Hour), LastSuccess: ago(3 * time.Hour), Error: "marketplace offline", NextAttempt: now.Add(time.Hour)}, "marketplace offline"},
		{"deferred for an hour", &KindUpdateState{LastAttempt: ago(time.Minute), LastSuccess: ago(2 * time.Hour), DeferredSince: ago(time.Hour)}, ""},
		{"deferred for over a day", &KindUpdateState{LastAttempt: ago(time.Minute), LastSuccess: ago(20 * time.Hour), DeferredSince: ago(26 * time.Hour)}, ""},
		{"never succeeded but only just deferred", &KindUpdateState{LastAttempt: ago(time.Minute), DeferredSince: ago(time.Minute)}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			st := PluginUpdateState{Kinds: map[Kind]*KindUpdateState{}}
			if tc.state != nil {
				st.Kinds[KindCodex] = tc.state
			}
			if err := WritePluginUpdateState(home, st); err != nil {
				t.Fatal(err)
			}
			d := Doctor{Home: home, Now: func() time.Time { return now },
				Installed: func(context.Context) []Kind { return []Kind{KindClaude, KindCodex} }}
			rows := map[string]Check{}
			for _, c := range d.pluginUpdates(context.Background()) {
				rows[c.Name] = c
			}
			if len(rows) != 2 {
				t.Fatalf("rows = %v, want one per installed kind", rows)
			}
			got, ok := rows[KindCodex.Display()+" plugin updates"]
			if !ok {
				t.Fatalf("no codex row in %v", rows)
			}
			// A warning is shown but never fails doctor: with agents running,
			// a day of deferral is the normal state, not a broken install.
			if !got.OK || !strings.Contains(got.Detail, tc.detail) {
				t.Fatalf("codex row = %+v, want a passing row with %q in the detail", got, tc.detail)
			}
			if rows[KindClaude.Display()+" plugin updates"].Detail == "" {
				t.Fatalf("claude row is empty: %+v", rows)
			}
		})
	}
}

func TestDoctorPluginUpdateRowsWhenTheStateFileIsBroken(t *testing.T) {
	home := t.TempDir()
	if err := WritePluginUpdateState(home, PluginUpdateState{}); err != nil {
		t.Fatal(err)
	}
	// replace it with garbage
	if err := os.WriteFile(PluginUpdateStatePath(home), []byte("{oops"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := Doctor{Home: home, Installed: func(context.Context) []Kind { return []Kind{KindClaude} }}
	rows := d.pluginUpdates(context.Background())
	if len(rows) != 1 || rows[0].OK {
		t.Fatalf("rows = %+v, want one failing row for an unreadable state file", rows)
	}
}
