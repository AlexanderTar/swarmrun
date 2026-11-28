package usagegate

import (
	"context"
	"testing"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/catalog"
	"github.com/AlexanderTar/swarmrun/internal/db"
	"github.com/AlexanderTar/swarmrun/internal/db/dbtest"
	"github.com/AlexanderTar/swarmrun/internal/events"
	"github.com/AlexanderTar/swarmrun/internal/kinds"
	"github.com/AlexanderTar/swarmrun/internal/runtime"
	"github.com/AlexanderTar/swarmrun/internal/settings"
	"github.com/AlexanderTar/swarmrun/internal/usage"
)

var now = time.Date(2026, 9, 19, 12, 0, 0, 0, time.UTC)

// Exhausted reads only the headline meter. A per-model meter at its cap (e.g.
// seven_day_opus) does not block every other model on that kind, so counting
// it would wrongly refuse or redirect a spawn that would succeed.
func TestExhausted(t *testing.T) {
	later, past := now.Add(time.Hour), now.Add(-time.Hour)
	for _, tc := range []struct {
		name string
		snap usage.Snapshot
		want bool
	}{
		{"headline at the cap with a reset ahead", usage.Snapshot{Meters: []usage.Meter{{ID: "five_hour", UsedPct: 100, ResetsAt: &later}}}, true},
		{"just below the cap", usage.Snapshot{Meters: []usage.Meter{{ID: "five_hour", UsedPct: 99.9}}}, false},
		{"stale snapshot", usage.Snapshot{Stale: true, Meters: []usage.Meter{{ID: "five_hour", UsedPct: 100}}}, false},
		{"fetch error beside a 100% meter", usage.Snapshot{Error: "network blip", Meters: []usage.Meter{{ID: "five_hour", UsedPct: 100}}}, false},
		{"no meters", usage.Snapshot{}, false},
		{"100% but the reset already passed", usage.Snapshot{Meters: []usage.Meter{{ID: "five_hour", UsedPct: 100, ResetsAt: &past}}}, false},
		{"per-model meter at the cap, headline low", usage.Snapshot{HeadlineID: "five_hour", Meters: []usage.Meter{
			{ID: "five_hour", UsedPct: 20}, {ID: "seven_day_opus", UsedPct: 100}}}, false},
		{"headline at the cap, others low", usage.Snapshot{HeadlineID: "five_hour", Meters: []usage.Meter{
			{ID: "five_hour", UsedPct: 100}, {ID: "seven_day_opus", UsedPct: 10}}}, true},
		// An empty or non-matching HeadlineID falls back to the first meter, as the menu bar does.
		{"no headline id: the first meter is the headline", usage.Snapshot{Meters: []usage.Meter{{ID: "only", UsedPct: 100}}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Exhausted(tc.snap, now); got != tc.want {
				t.Fatalf("Exhausted = %v, want %v", got, tc.want)
			}
		})
	}
}

// ---- Gate, against a real Poller ----

// stubModelsFor answers for every default role (opus/sonnet/haiku/fable):
// settings.Store.Put's own validate() calls it for every role default, even
// ones this test never touches.
func stubModelsFor(context.Context, kinds.AgentKind) ([]catalog.CatalogModel, string, error) {
	return []catalog.CatalogModel{
		{ID: "opus", Label: "Opus", Efforts: []string{}, AdvisorCapable: true},
		{ID: "sonnet", Label: "Sonnet", Efforts: []string{}, AdvisorCapable: true},
		{ID: "haiku", Label: "Haiku", Efforts: []string{}, AdvisorCapable: false},
		{ID: "fable", Label: "Fable", Efforts: []string{}, AdvisorCapable: true},
	}, "opus", nil
}

func newSettings(t *testing.T, d *db.DB, enabled ...kinds.AgentKind) *settings.Store {
	t.Helper()
	st := &settings.Store{DB: d, Events: events.New(d, time.Now), Now: time.Now, ModelsFor: stubModelsFor}
	cfg, err := st.Get(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cfg.EnabledAgents = enabled
	if _, err := st.Put(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestGateExhaustedAfterRefresh(t *testing.T) {
	d := dbtest.Open(t)
	st := newSettings(t, d, kinds.Claude)
	src := usage.Source{Agent: runtime.Claude, Fetch: func(context.Context) ([]usage.Meter, string, error) {
		return []usage.Meter{{ID: "five_hour", UsedPct: 100}}, "five_hour", nil
	}}
	p := &usage.Poller{DB: d, Events: events.New(d, time.Now), Settings: st, Now: time.Now, Sources: []usage.Source{src}}
	if err := p.RefreshOne(context.Background(), runtime.Claude); err != nil {
		t.Fatal(err)
	}
	g := &Gate{Poller: p}
	if !g.Exhausted(context.Background(), runtime.Claude) {
		t.Fatal("want exhausted after a 100%% refresh")
	}
}

func TestGateFalseWhenNeverPolled(t *testing.T) {
	d := dbtest.Open(t)
	st := newSettings(t, d, kinds.Claude)
	p := &usage.Poller{DB: d, Events: events.New(d, time.Now), Settings: st, Now: time.Now}
	g := &Gate{Poller: p}
	if g.Exhausted(context.Background(), runtime.Codex) {
		t.Fatal("a kind that was never polled must not count as exhausted")
	}
}

// agy's Claude & GPT quota at 100 % must not mark agy exhausted while its
// native Gemini quota is barely used (live 2026-09-26: a researcher fell
// back to Claude for exactly this reason).
func TestAgyNotExhaustedByExtraModels(t *testing.T) {
	meters, headline, err := usage.ParseAgyQuota([]byte(`{"groups":[
	  {"displayName":"Gemini Models","buckets":[
	    {"window":"5h","remainingFraction":0.94,"resetTime":"2026-09-19T15:00:00Z"}]},
	  {"displayName":"Claude and GPT models","buckets":[
	    {"window":"5h","remainingFraction":0,"resetTime":"2026-09-19T14:00:00Z"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	snap := usage.Snapshot{Agent: kinds.Agy, Meters: meters, HeadlineID: headline}
	if Exhausted(snap, now) {
		t.Fatalf("agy exhausted by its extra-model meter: %+v headline %q", meters, headline)
	}
}
