package items_test

import (
	"encoding/base64"
	"encoding/json"
	"slices"
	"strconv"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/attribution"
	"github.com/AlexanderTar/swarmrun/internal/items"
)

// stamp pins an item's updated_at so paging order is exact, ties included.
func stamp(t *testing.T, s *items.Store, it items.Item, ms int64) {
	t.Helper()
	exec(t, s.DB, `UPDATE items SET updated_at = ? WHERE id = ?`, ms, it.ID)
}

func keysOf(p items.CompactPage) []string {
	out := []string{}
	for _, r := range p.Rows {
		out = append(out, r.Key)
	}
	return out
}

// compactBoard: two open epics, a done epic, a cancelled bug, an archived chore, and a tree under the first epic.
type compactBoard struct {
	s                                 *items.Store
	epicA, epicB, doneEpic, cancelled items.Item
	story, task                       items.Item
}

func newCompactBoard(t *testing.T) compactBoard {
	t.Helper()
	s := newStore(t)
	b := compactBoard{s: s}
	b.epicA = mk(t, s, items.Epic, "", "Alpha login")
	b.epicB = mk(t, s, items.Epic, "", "Beta billing")
	b.doneEpic = mk(t, s, items.Epic, "", "Gamma done")
	b.cancelled = mk(t, s, items.Bug, "", "Delta cancelled")
	b.story = mk(t, s, items.Story, b.epicA.Key, "Alpha story")
	b.task = mk(t, s, items.Task, b.story.Key, "Alpha task")
	archived := mk(t, s, items.Chore, "", "Archived chore")
	exec(t, s.DB, `UPDATE items SET status = 'done' WHERE id = ?`, b.doneEpic.ID)
	exec(t, s.DB, `UPDATE items SET status = 'cancelled' WHERE id = ?`, b.cancelled.ID)
	exec(t, s.DB, `UPDATE items SET archived_at = 1 WHERE id = ?`, archived.ID)
	for i, it := range []items.Item{b.epicA, b.epicB, b.doneEpic, b.cancelled, b.story, b.task} {
		stamp(t, s, it, int64(1000-i*100)) // newest first in creation order
	}
	return b
}

func TestListCompactDefaultsToOpenTopLevelNewestFirst(t *testing.T) {
	b := newCompactBoard(t)
	seedRequest(t, b.s.DB, b.epicB, "question", "open")
	seedRequest(t, b.s.DB, b.epicB, "question", "open")
	seedRequest(t, b.s.DB, b.epicB, "question", "answered")

	page, err := b.s.ListCompact(ctx, items.CompactFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := keysOf(page), []string{b.epicA.Key, b.epicB.Key}; !slices.Equal(got, want) {
		t.Fatalf("keys = %v, want the open top-level items %v (not done, cancelled, archived or nested)", got, want)
	}
	if page.NextCursor != "" {
		t.Errorf("next cursor %q on a single page", page.NextCursor)
	}
	a, bb := page.Rows[0], page.Rows[1]
	if a.Title != "Alpha login" || a.Type != items.Epic || a.UpdatedAt != 1000 || a.OpenRequests != 0 {
		t.Errorf("row = %+v", a)
	}
	if bb.OpenRequests != 2 {
		t.Errorf("open requests = %d, want 2 (the answered one doesn't count)", bb.OpenRequests)
	}
}

func TestListCompactNarrowing(t *testing.T) {
	b := newCompactBoard(t)
	for _, tc := range []struct {
		name string
		f    items.CompactFilter
		want []string
	}{
		{"a status replaces the open default and reaches done ones", items.CompactFilter{Status: items.Done}, []string{b.doneEpic.Key}},
		{"cancelled status", items.CompactFilter{Status: "cancelled"}, []string{b.cancelled.Key}},
		{"type", items.CompactFilter{Type: items.Bug}, []string{}},
		{"type and status", items.CompactFilter{Type: items.Bug, Status: "cancelled"}, []string{b.cancelled.Key}},
		{"title text, any case", items.CompactFilter{Q: "BILLING"}, []string{b.epicB.Key}},
		{"key text", items.CompactFilter{Q: b.epicA.Key}, []string{b.epicA.Key}},
		{"a root lists its whole tree, itself included, at every depth", items.CompactFilter{Root: b.epicA.Key}, []string{b.epicA.Key, b.story.Key, b.task.Key}},
		{"a root with a type", items.CompactFilter{Root: b.epicA.Key, Type: items.Task}, []string{b.task.Key}},
		{"an unknown root", items.CompactFilter{Root: "EPIC-999"}, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page, err := b.s.ListCompact(ctx, tc.f)
			if err != nil {
				t.Fatal(err)
			}
			if got := keysOf(page); !slices.Equal(got, tc.want) {
				t.Fatalf("keys = %v, want %v", got, tc.want)
			}
			if page.Rows == nil {
				t.Error("an empty page must be an empty slice, not nil")
			}
		})
	}
}

func TestListCompactPagesWithoutSkippingOrRepeatingTies(t *testing.T) {
	s := newStore(t)
	for i := range 7 {
		it := mk(t, s, items.Chore, "", "Chore "+strconv.Itoa(i))
		stamp(t, s, it, int64(500-(i/3)*100)) // groups of three share an updated_at
	}
	all, err := s.ListCompact(ctx, items.CompactFilter{Limit: 200})
	if err != nil || len(all.Rows) != 7 || all.NextCursor != "" {
		t.Fatalf("all = %v, %v", keysOf(all), err)
	}

	var got []string
	cursor, pages := "", 0
	for {
		page, err := s.ListCompact(ctx, items.CompactFilter{Limit: 2, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		pages++
		if len(page.Rows) > 2 {
			t.Fatalf("page of %d with limit 2", len(page.Rows))
		}
		got = append(got, keysOf(page)...)
		if cursor = page.NextCursor; cursor == "" {
			break
		}
		if pages > 10 {
			t.Fatal("paging does not end")
		}
	}
	if !slices.Equal(got, keysOf(all)) || pages != 4 {
		t.Fatalf("paged = %v in %d pages, want %v in 4", got, pages, keysOf(all))
	}

	// an item written after the first page lands before the cursor: no row is repeated
	first, _ := s.ListCompact(ctx, items.CompactFilter{Limit: 2})
	late := mk(t, s, items.Chore, "", "Late")
	stamp(t, s, late, 9999)
	next, _ := s.ListCompact(ctx, items.CompactFilter{Limit: 2, Cursor: first.NextCursor})
	for _, r := range next.Rows {
		if r.Key == late.Key || slices.Contains(keysOf(first), r.Key) {
			t.Errorf("page 2 repeated or jumped to %s", r.Key)
		}
	}
}

func TestListCompactLimitsAndBadInput(t *testing.T) {
	s := newStore(t)
	for i := range items.CompactDefaultLimit + 3 {
		mk(t, s, items.Chore, "", "Chore "+strconv.Itoa(i))
	}
	def, err := s.ListCompact(ctx, items.CompactFilter{})
	if err != nil || len(def.Rows) != items.CompactDefaultLimit || def.NextCursor == "" {
		t.Fatalf("default limit: %d rows, cursor %q, %v", len(def.Rows), def.NextCursor, err)
	}
	for i := len(def.Rows) + 3; i < items.CompactMaxLimit+5; i++ {
		mk(t, s, items.Chore, "", "Chore "+strconv.Itoa(i))
	}
	huge, err := s.ListCompact(ctx, items.CompactFilter{Limit: 100000})
	if err != nil || len(huge.Rows) != items.CompactMaxLimit || huge.NextCursor == "" {
		t.Fatalf("a huge limit is clamped to %d, not refused: %d rows, cursor %q, %v", items.CompactMaxLimit, len(huge.Rows), huge.NextCursor, err)
	}

	badCursor := base64.RawURLEncoding.EncodeToString([]byte(`{"u":5}`)) // no id
	for name, f := range map[string]items.CompactFilter{
		"negative limit":    {Limit: -1},
		"unknown type":      {Type: "saga"},
		"unknown status":    {Status: "limbo"},
		"cursor not base64": {Cursor: "!!!"},
		"cursor not json":   {Cursor: base64.RawURLEncoding.EncodeToString([]byte("nope"))},
		"cursor without id": {Cursor: badCursor},
	} {
		if _, err := s.ListCompact(ctx, f); code(err) != items.CodeBadRequest {
			t.Errorf("%s: err = %v, want a bad request", name, err)
		}
	}
}

func TestAnItemRemembersTheAssistantThatCreatedIt(t *testing.T) {
	s := newStore(t)
	byAssistant := attribution.With(ctx, attribution.Who{GrantID: "gnt_7", ClientName: "Muse"})
	made, err := s.Create(byAssistant, items.CreateInput{Type: items.Chore, Title: "From chat", Status: items.Draft}, items.User("assistant"))
	if err != nil {
		t.Fatal(err)
	}
	if got := mustGet(t, s, made.Key); got.CreatedByGrantID != "gnt_7" || got.CreatedByClient != "Muse" {
		t.Errorf("created by %q / %q, want gnt_7 / Muse", got.CreatedByGrantID, got.CreatedByClient)
	}
	// editing it later as the user does not take the credit away or move it
	title := "Edited by the user"
	if _, err := s.Update(ctx, made.Key, items.Patch{Title: &title, Revision: made.Revision}, user); err != nil {
		t.Fatal(err)
	}
	if got := mustGet(t, s, made.Key); got.CreatedByGrantID != "gnt_7" || got.Title != title {
		t.Errorf("after a user edit: %+v", got)
	}

	plain := mk(t, s, items.Chore, "", "By the board")
	if got := mustGet(t, s, plain.Key); got.CreatedByGrantID != "" || got.CreatedByClient != "" {
		t.Errorf("an item the board made is credited to %q / %q", got.CreatedByGrantID, got.CreatedByClient)
	}
}

func TestItemEventsNameTheActorBehindTheCall(t *testing.T) {
	s := newStore(t)
	agent := attribution.WithActor(ctx, attribution.Actor{Kind: attribution.ActorAgent, Name: "coder-1"})
	it, err := s.Create(agent, items.CreateInput{Type: items.Chore, Title: "T"}, items.Daemon())
	if err != nil {
		t.Fatal(err)
	}
	evs, err := s.Events.ForItem(ctx, it.Key, 10)
	if err != nil || len(evs) == 0 {
		t.Fatalf("events = %+v, %v", evs, err)
	}
	var p map[string]any
	if err := json.Unmarshal(evs[0].Payload, &p); err != nil || p["actor"] != "agent" || p["actor_name"] != "coder-1" {
		t.Errorf("item.changed payload = %s", evs[0].Payload)
	}

	byAssistant := attribution.With(ctx, attribution.Who{GrantID: "gnt_7", ClientName: "Muse"})
	title := "renamed"
	if _, err := s.Update(byAssistant, it.Key, items.Patch{Title: &title, Revision: it.Revision}, user); err != nil {
		t.Fatal(err)
	}
	evs, _ = s.Events.ForItem(ctx, it.Key, 1)
	p = nil
	if err := json.Unmarshal(evs[0].Payload, &p); err != nil || p["via"] != "assistant" || p["grant_id"] != "gnt_7" || p["client_name"] != "Muse" {
		t.Errorf("an assistant's edit is not attributed: %s", evs[0].Payload)
	}
}
