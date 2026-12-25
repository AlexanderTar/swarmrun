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
	// codexRow writes the state and returns the Codex row the clock shows;
	// every doctor run has two installed kinds, so it also checks the row count.
	codexRow := func(t *testing.T, state *KindUpdateState, at time.Time) Check {
		t.Helper()
		home := t.TempDir()
		st := PluginUpdateState{Kinds: map[Kind]*KindUpdateState{}}
		if state != nil {
			st.Kinds[KindCodex] = state
		}
		if err := WritePluginUpdateState(home, st); err != nil {
			t.Fatal(err)
		}
		d := Doctor{Home: home, Now: func() time.Time { return at },
			Installed: func(context.Context) []Kind { return []Kind{KindClaude, KindCodex} }}
		rows := map[string]Check{}
		for _, c := range d.pluginUpdates(context.Background()) {
			rows[c.Name] = c
		}
		if len(rows) != 2 {
			t.Fatalf("rows = %v, want one per installed kind", rows)
		}
		if rows[KindClaude.Display()+" plugin updates"].Detail == "" {
			t.Fatalf("claude row is empty: %+v", rows)
		}
		got, ok := rows[KindCodex.Display()+" plugin updates"]
		if !ok {
			t.Fatalf("no codex row in %v", rows)
		}
		return got
	}
	updated := &KindUpdateState{LastAttempt: ago(time.Hour), LastSuccess: ago(time.Hour), Versions: map[string]string{"superpowers": "7.0.2"}}
	stale := &KindUpdateState{LastAttempt: ago(time.Hour), LastSuccess: ago(25 * time.Hour)}
	deferredHour := &KindUpdateState{LastAttempt: ago(time.Minute), LastSuccess: ago(2 * time.Hour), DeferredSince: ago(time.Hour)}
	deferredDay := &KindUpdateState{LastAttempt: ago(time.Minute), LastSuccess: ago(20 * time.Hour), DeferredSince: ago(26 * time.Hour)}
	withoutDeferral := func(s *KindUpdateState) *KindUpdateState { c := *s; c.DeferredSince = time.Time{}; return &c }

	// A warning never fails doctor: with agents running, a day of deferral is
	// the normal state, not a broken install.
	t.Run("rows that show data from the state", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			state  *KindUpdateState // nil: the kind is not in the file
			detail string           // from the state, not copy
		}{
			{"updated an hour ago", updated, "7.0.2"},
			{"last attempt failed", &KindUpdateState{LastAttempt: ago(time.Hour), LastSuccess: ago(3 * time.Hour), Error: "marketplace offline", NextAttempt: now.Add(time.Hour)}, "marketplace offline"},
			{"never ran", nil, ""},
			{"file entry with no attempt", &KindUpdateState{}, ""},
			{"never succeeded but only just deferred", &KindUpdateState{LastAttempt: ago(time.Minute), DeferredSince: ago(time.Minute)}, ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				got := codexRow(t, tc.state, now)
				if !got.OK || !strings.Contains(got.Detail, tc.detail) {
					t.Fatalf("codex row = %+v, want a passing row with %q in the detail", got, tc.detail)
				}
			})
		}
	})

	// A warning is the row the same state would not show were the cause
	// absent, so these compare against the healthy row, never against copy.
	for _, tc := range []struct {
		name       string
		state      *KindUpdateState
		healthy    *KindUpdateState // the same kind with the cause removed
		healthyAt  time.Time        // the clock for the healthy row
		wantWarned bool
	}{
		{"last success is over a day old", stale, stale, stale.LastSuccess.Add(time.Hour), true},
		{"deferred for over a day", deferredDay, withoutDeferral(deferredDay), now, true},
		{"deferred for an hour", deferredHour, withoutDeferral(deferredHour), now, false},
		{"updated an hour ago", updated, updated, now, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, healthy := codexRow(t, tc.state, now), codexRow(t, tc.healthy, tc.healthyAt)
			if !got.OK {
				t.Fatalf("codex row = %+v, a warning must still pass doctor", got)
			}
			if warned := got.Detail != healthy.Detail; warned != tc.wantWarned {
				t.Fatalf("warned = %v, want %v\n row:     %q\n healthy: %q", warned, tc.wantWarned, got.Detail, healthy.Detail)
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
