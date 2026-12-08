package install

import (
	"strings"
	"testing"
	"time"
)

func TestDoctorShowsTheSwarmUpdateState(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	ready := &UpdateInfo{SHA: "0123456789abcdef", Subject: "add the updater"}
	failedRun := func(step string) *SelfUpdateRun {
		return &SelfUpdateRun{SHA: "0123456789abcdef", State: RunFailed, StartedAt: now.Add(-time.Hour), FinishedAt: now.Add(-50 * time.Minute),
			Failed: step, Error: "make: *** [build] Error 2"}
	}
	for _, tc := range []struct {
		name   string
		state  *SelfUpdateState
		run    *SelfUpdateRun
		ok     bool
		detail []string // each must appear
		absent []string // none may appear
	}{
		{"nothing written yet shows no row", nil, nil, false, nil, nil},
		{"current", &SelfUpdateState{CheckedAt: now.Add(-time.Minute)}, nil, true, []string{"Up to date"}, []string{"ready", "failed"}},
		{"update ready", &SelfUpdateState{CheckedAt: now, Ready: ready}, nil, true, []string{"0123456", "add the updater", "Needs you"}, []string{"0123456789abcdef"}},
		{"sent back", &SelfUpdateState{CheckedAt: now, Declined: ready}, nil, true, []string{"sent back", "0123456", "add the updater"}, []string{"Up to date", "ready"}},
		{"dirty checkout", &SelfUpdateState{CheckedAt: now, Warn: "/src/swarmrun has uncommitted changes"}, nil, true, []string{"/src/swarmrun has uncommitted changes"}, nil},
		{"running", &SelfUpdateState{CheckedAt: now, Ready: ready}, &SelfUpdateRun{SHA: "0123456789abcdef", State: RunRunning, StartedAt: now.Add(-time.Minute)}, true, []string{"Updating to 0123456"}, nil},
		{"a run that died long ago is not still running", &SelfUpdateState{CheckedAt: now}, &SelfUpdateRun{SHA: "abc", State: RunRunning, StartedAt: now.Add(-5 * time.Hour)}, true, []string{"Up to date"}, []string{"Updating"}},
		{"build failed: installed Swarm untouched", &SelfUpdateState{CheckedAt: now, Ready: ready}, failedRun("build"), true, []string{"build step", "make: *** [build] Error 2", "unchanged", "add the updater"}, nil},
		{"pull failed", &SelfUpdateState{CheckedAt: now}, failedRun("pull"), true, []string{"pull step", "unchanged"}, nil},
		{"restart failed fails doctor", &SelfUpdateState{CheckedAt: now}, failedRun("restart"), false, []string{"restart step", "make: *** [build] Error 2"}, []string{"unchanged"}},
		{"successful run", &SelfUpdateState{CheckedAt: now}, &SelfUpdateRun{State: RunOK, SHA: "abc", StartedAt: now.Add(-time.Hour)}, true, []string{"Up to date"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			if tc.state != nil {
				if err := writeSelfUpdateState(home, *tc.state); err != nil {
					t.Fatal(err)
				}
			}
			if tc.run != nil {
				if err := writeSelfUpdateRun(home, *tc.run); err != nil {
					t.Fatal(err)
				}
			}
			d := Doctor{Home: home, Now: func() time.Time { return now }}
			got, shown := d.selfUpdate()
			if !shown {
				if tc.detail != nil {
					t.Fatal("no Swarm updates row")
				}
				return
			}
			if got.Name != "Swarm updates" || got.OK != tc.ok {
				t.Fatalf("row = %+v, want a Swarm updates row with ok = %v", got, tc.ok)
			}
			for _, s := range tc.detail {
				if !strings.Contains(got.Detail, s) {
					t.Errorf("detail = %q, want it to contain %q", got.Detail, s)
				}
			}
			for _, s := range tc.absent {
				if strings.Contains(got.Detail, s) {
					t.Errorf("detail = %q, must not contain %q", got.Detail, s)
				}
			}
		})
	}
}
