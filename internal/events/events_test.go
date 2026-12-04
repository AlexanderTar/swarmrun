package events_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/attribution"
	"github.com/AlexanderTar/swarmrun/internal/db/dbtest"
	"github.com/AlexanderTar/swarmrun/internal/events"
)

var ctx = context.Background()

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newStore(t *testing.T) (*events.Store, *clock) {
	c := &clock{t: time.Date(2026, 9, 17, 10, 0, 0, 0, time.UTC)}
	return events.New(dbtest.Open(t), c.now), c
}

func TestPublishAndAfterInOrder(t *testing.T) {
	s, _ := newStore(t)
	for _, key := range []string{"EPIC-1", "TASK-1", "TASK-2"} {
		if _, err := s.Publish(ctx, events.ItemChanged, map[string]string{"key": key, "root_key": "EPIC-1"}); err != nil {
			t.Fatal(err)
		}
	}
	evs, err := s.After(ctx, 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 2 || evs[0].Seq != 2 || evs[1].Seq != 3 || evs[0].Type != "item.changed" {
		t.Fatalf("After = %+v", evs)
	}
	var p map[string]string
	json.Unmarshal(evs[0].Payload, &p)
	if p["key"] != "TASK-1" {
		t.Fatalf("payload = %s", evs[0].Payload)
	}
	if evs, _ := s.After(ctx, 0, 2); len(evs) != 2 {
		t.Fatalf("limit ignored: %d", len(evs))
	}
	if n, _ := s.Latest(ctx); n != 3 {
		t.Fatalf("Latest = %d", n)
	}
}

func TestAppendIsRolledBackWithTheTransaction(t *testing.T) {
	s, _ := newStore(t)
	tx, _ := s.DB.BeginTx(ctx, nil)
	if _, err := s.Append(ctx, tx, events.SettingsChanged, map[string]int{"a": 1}); err != nil {
		t.Fatal(err)
	}
	tx.Rollback()
	if evs, _ := s.After(ctx, 0, 10); len(evs) != 0 {
		t.Fatalf("rolled-back event visible: %+v", evs)
	}
	err := s.DB.Tx(ctx, func(tx *sql.Tx) error {
		_, err := s.Append(ctx, tx, events.SettingsChanged, nil)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if evs, _ := s.After(ctx, 0, 10); len(evs) != 1 || string(evs[0].Payload) != "null" {
		t.Fatalf("committed event = %+v", evs)
	}
}

func TestSubscribersAreWokenAndCanLeave(t *testing.T) {
	s, _ := newStore(t)
	ch, cancel := s.Subscribe()
	other, cancelOther := s.Subscribe()
	cancelOther()
	s.Publish(ctx, events.CatalogChanged, []int{})
	s.Publish(ctx, events.CatalogChanged, []int{}) // coalesces; must not block
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("subscriber not woken")
	}
	select {
	case <-other:
		t.Fatal("cancelled subscriber woken")
	default:
	}
	cancel()
	cancel() // idempotent
}

func TestExpiredAndPrune(t *testing.T) {
	s, c := newStore(t)
	s.Publish(ctx, events.ItemChanged, nil) // seq 1, day 0
	c.t = c.t.Add(8 * 24 * time.Hour)
	s.Publish(ctx, events.ItemChanged, nil) // seq 2, day 8
	s.Publish(ctx, events.ItemChanged, nil) // seq 3
	for after, want := range map[int64]bool{0: false, 1: false, 2: false, 3: false, 99: true} {
		if got, _ := s.Expired(ctx, after); got != want {
			t.Errorf("before prune Expired(%d) = %v", after, got)
		}
	}
	n, err := s.Prune(ctx, 7*24*time.Hour)
	if err != nil || n != 1 {
		t.Fatalf("Prune = %d, %v", n, err)
	}
	for after, want := range map[int64]bool{0: false, 1: false, 2: false, 3: false} {
		if got, _ := s.Expired(ctx, after); got != want {
			t.Errorf("after prune Expired(%d) = %v", after, got)
		}
	}
	c.t = c.t.Add(8 * 24 * time.Hour)
	s.Prune(ctx, 7*24*time.Hour) // table now empty; latest stays 3
	if got, _ := s.Expired(ctx, 1); !got {
		t.Error("cursor 1 must be expired once everything after it was pruned")
	}
	if got, _ := s.Expired(ctx, 3); got {
		t.Error("cursor at latest is never expired")
	}
	if n, _ := s.Latest(ctx); n != 3 {
		t.Errorf("Latest after prune = %d", n)
	}
}

// A clock that regresses (sleep/wake, NTP step) must not punch a hole in the
// middle of the feed: a reconnecting client would silently miss those events.
func TestPruneDeletesAPrefixOnly(t *testing.T) {
	s, c := newStore(t)
	s.Publish(ctx, events.ItemChanged, nil) // seq 1, day 0
	c.t = c.t.Add(8 * 24 * time.Hour)
	s.Publish(ctx, events.ItemChanged, nil) // seq 2, day 8
	c.t = c.t.Add(-8 * 24 * time.Hour)
	s.Publish(ctx, events.ItemChanged, nil) // seq 3, back at day 0
	c.t = c.t.Add(8 * 24 * time.Hour)

	if n, err := s.Prune(ctx, 7*24*time.Hour); err != nil || n != 1 {
		t.Fatalf("Prune = %d, %v", n, err)
	}
	evs, err := s.After(ctx, 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 2 || evs[0].Seq != 2 || evs[1].Seq != 3 {
		t.Fatalf("After(1) = %+v, want seq 2 and 3", evs)
	}
	if got, _ := s.Expired(ctx, 1); got {
		t.Error("cursor 1 is still served, so it is not expired")
	}
}

func payloadOf(t *testing.T, s *events.Store, seq int64) map[string]any {
	t.Helper()
	evs, err := s.After(ctx, seq-1, 1)
	if err != nil || len(evs) != 1 || evs[0].Seq != seq {
		t.Fatalf("After(%d) = %+v, %v", seq-1, evs, err)
	}
	var p map[string]any
	if err := json.Unmarshal(evs[0].Payload, &p); err != nil {
		t.Fatalf("payload %s: %v", evs[0].Payload, err)
	}
	return p
}

func TestAttributedEventsNameWhoCausedThem(t *testing.T) {
	assistant := attribution.With(ctx, attribution.Who{GrantID: "gnt_1", ClientName: "Muse"})
	user := attribution.WithActor(ctx, attribution.Actor{Kind: attribution.ActorUser})
	agent := attribution.WithActor(ctx, attribution.Actor{Kind: attribution.ActorAgent, Name: "coder-1"})
	both := attribution.WithActor(assistant, attribution.Actor{Kind: attribution.ActorUser})

	cases := []struct {
		name    string
		ctx     context.Context
		typ     string
		payload any
		want    map[string]any
	}{
		{"assistant on an item change", assistant, events.ItemChanged, map[string]any{"key": "TASK-1"},
			map[string]any{"key": "TASK-1", "via": "assistant", "grant_id": "gnt_1", "client_name": "Muse"}},
		{"assistant overwrites a via the payload already had", assistant, events.RequestResolved, map[string]any{"id": "r1", "via": "cli"},
			map[string]any{"id": "r1", "via": "assistant", "grant_id": "gnt_1", "client_name": "Muse"}},
		{"assistant wins when an actor is also set", both, events.AgentChanged, map[string]any{"name": "a"},
			map[string]any{"name": "a", "via": "assistant", "grant_id": "gnt_1", "client_name": "Muse"}},
		{"the user", user, events.ItemResolved, map[string]any{"key": "TASK-1"},
			map[string]any{"key": "TASK-1", "actor": "user"}},
		{"an agent", agent, events.ItemChanged, map[string]any{"key": "TASK-1"},
			map[string]any{"key": "TASK-1", "actor": "agent", "actor_name": "coder-1"}},
		{"the daemon itself", ctx, events.ItemChanged, map[string]any{"key": "TASK-1"},
			map[string]any{"key": "TASK-1"}},
		{"an event that does not say who", assistant, events.SettingsChanged, map[string]any{"a": 1},
			map[string]any{"a": float64(1)}},
	}
	s, _ := newStore(t)
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			seq, err := s.Publish(c.ctx, c.typ, c.payload)
			if err != nil || seq != int64(i+1) {
				t.Fatalf("Publish = %d, %v", seq, err)
			}
			got := payloadOf(t, s, seq)
			if len(got) != len(c.want) {
				t.Fatalf("payload = %v, want %v", got, c.want)
			}
			for k, v := range c.want {
				if got[k] != v {
					t.Errorf("payload = %v, want %v", got, c.want)
				}
			}
		})
	}
}

func TestAttributionLeavesNonObjectPayloadsAlone(t *testing.T) {
	s, _ := newStore(t)
	assistant := attribution.With(ctx, attribution.Who{GrantID: "gnt_1", ClientName: "Muse"})
	for i, payload := range []any{nil, []string{"a"}, "text"} {
		seq, err := s.Publish(assistant, events.ItemChanged, payload)
		if err != nil || seq != int64(i+1) {
			t.Fatalf("Publish(%v) = %d, %v", payload, seq, err)
		}
		want, _ := json.Marshal(payload)
		if evs, _ := s.After(ctx, seq-1, 1); string(evs[0].Payload) != string(want) {
			t.Errorf("payload %s, want it unchanged as %s", evs[0].Payload, want)
		}
	}
}

func TestForItemSelectsTheEventsThatConcernOneItem(t *testing.T) {
	s, _ := newStore(t)
	assistant := attribution.With(ctx, attribution.Who{GrantID: "gnt_1", ClientName: "Muse"})
	pub := func(c context.Context, typ string, payload map[string]any) int64 {
		t.Helper()
		seq, err := s.Publish(c, typ, payload)
		if err != nil {
			t.Fatal(err)
		}
		return seq
	}
	changed := pub(ctx, events.ItemChanged, map[string]any{"key": "TASK-1"})
	pub(ctx, events.ItemChanged, map[string]any{"key": "TASK-2"})
	resolvedReq := pub(ctx, events.RequestResolved, map[string]any{"item_key": "TASK-1", "id": "r1"})
	pub(ctx, events.RequestResolved, map[string]any{"item_key": "TASK-2", "id": "r2"})
	pub(ctx, events.AgentChanged, map[string]any{"root_key": "TASK-1", "name": "busy"}) // the daemon's own: skipped
	byAssistant := pub(assistant, events.AgentChanged, map[string]any{"root_key": "TASK-1", "name": "paused"})
	pub(assistant, events.AgentChanged, map[string]any{"root_key": "TASK-2", "name": "other"})
	closed := pub(ctx, events.ItemResolved, map[string]any{"key": "TASK-1", "resolved_by": "TASK-9"})
	pub(ctx, events.ItemResolved, map[string]any{"key": "TASK-2"})
	pub(ctx, events.ItemCrossRootEdit, map[string]any{"key": "TASK-1"}) // not an activity event

	got, err := s.ForItem(ctx, "TASK-1", 50)
	if err != nil {
		t.Fatal(err)
	}
	var seqs []int64
	for _, e := range got {
		seqs = append(seqs, e.Seq)
	}
	if want := []int64{closed, byAssistant, resolvedReq, changed}; !slices.Equal(seqs, want) {
		t.Fatalf("ForItem(TASK-1) seqs = %v, want %v newest first (types %v)", seqs, want, got)
	}
	if got[0].Type != events.ItemResolved {
		t.Errorf("the resolved-by close must be included, newest is %s", got[0].Type)
	}

	limited, _ := s.ForItem(ctx, "TASK-1", 2)
	if len(limited) != 2 || limited[0].Seq != closed || limited[1].Seq != byAssistant {
		t.Errorf("limit 2 = %+v, want the two newest", limited)
	}
	if none, err := s.ForItem(ctx, "TASK-404", 50); err != nil || len(none) != 0 {
		t.Errorf("an item with no activity: %+v, %v", none, err)
	}
}
