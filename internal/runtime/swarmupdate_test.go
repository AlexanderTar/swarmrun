package runtime

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func openSwarmUpdates(t *testing.T, s *Store) []RequestWire {
	t.Helper()
	rows, err := s.DB.QueryContext(context.Background(), `SELECT id FROM requests WHERE kind = 'swarm_update' AND state = 'open' ORDER BY created_at, id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []RequestWire
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		w, err := s.RequestWireByID(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, w)
	}
	return out
}

func TestSwarmUpdateRequestStaysSingleAndFollowsTheNewestSha(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _, _ := newStore(t)

	if _, err := s.EnsureSwarmUpdateRequest(ctx, "aaaaaaa1111", "first change"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EnsureSwarmUpdateRequest(ctx, "aaaaaaa1111", "first change"); err != nil {
		t.Fatal(err)
	}
	open := openSwarmUpdates(t, s)
	if len(open) != 1 || open[0].ItemKey != "" || !strings.Contains(open[0].Prompt, "first change") {
		t.Fatalf("open requests = %+v, want one with no item that names the change", open)
	}
	id := open[0].ID

	if _, err := s.EnsureSwarmUpdateRequest(ctx, "bbbbbbb2222", "second change"); err != nil {
		t.Fatal(err)
	}
	open = openSwarmUpdates(t, s)
	if len(open) != 1 || open[0].ID != id || !strings.Contains(open[0].Prompt, "second change") || strings.Contains(open[0].Prompt, "first change") {
		t.Fatalf("open requests = %+v, want the same request rewritten for the newer sha", open)
	}
}

func TestDecidedSwarmUpdateRequestIsReplacedByANewOneForTheNextSha(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _, _ := newStore(t)
	s.RegisterRequestHandler(KindSwarmUpdate, (&handlerCalls{}).handle)
	if _, err := s.EnsureSwarmUpdateRequest(ctx, "aaaaaaa1111", "first change"); err != nil {
		t.Fatal(err)
	}
	opened := openSwarmUpdates(t, s)
	if len(opened) != 1 {
		t.Fatalf("open requests = %+v, want one", opened)
	}
	first := opened[0].ID
	if _, err := s.RequestChanges(ctx, first, "not now", "board"); err != nil {
		t.Fatal(err)
	}
	if n := len(openSwarmUpdates(t, s)); n != 0 {
		t.Fatalf("%d open after the user sent it back, want 0", n)
	}
	if _, err := s.EnsureSwarmUpdateRequest(ctx, "bbbbbbb2222", "second change"); err != nil {
		t.Fatal(err)
	}
	if open := openSwarmUpdates(t, s); len(open) != 1 || open[0].ID == first {
		t.Fatalf("open = %+v, want a fresh request for the next sha", open)
	}
}

func TestSendingASwarmUpdateBackStopsTheHourlyPassAskingForThatShaButNotTheNextOne(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _, _ := newStore(t)
	s.RegisterRequestHandler(KindSwarmUpdate, (&handlerCalls{}).handle)
	id, err := s.EnsureSwarmUpdateRequest(ctx, "aaaaaaa1111", "first change")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RequestChanges(ctx, id, "not now", "board"); err != nil {
		t.Fatal(err)
	}

	if _, err := s.EnsureSwarmUpdateRequest(ctx, "aaaaaaa1111", "first change"); !errors.Is(err, ErrSwarmUpdateDeclined) {
		t.Fatalf("err = %v, want ErrSwarmUpdateDeclined for the sha the user sent back", err)
	}
	if n := len(openSwarmUpdates(t, s)); n != 0 {
		t.Fatalf("%d open after the next hourly pass for the declined sha, want 0", n)
	}
	if _, err := s.EnsureSwarmUpdateRequest(ctx, "bbbbbbb2222", "second change"); err != nil {
		t.Fatal(err)
	}
	if n := len(openSwarmUpdates(t, s)); n != 1 {
		t.Fatalf("%d open for a new sha, want 1", n)
	}
}

func TestClosingSwarmUpdateRequestsWithdrawsTheOpenOne(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _, _ := newStore(t)
	if err := s.CloseSwarmUpdateRequests(ctx); err != nil {
		t.Fatalf("closing with nothing open: %v", err)
	}
	id, err := s.EnsureSwarmUpdateRequest(ctx, "aaaaaaa1111", "first change")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CloseSwarmUpdateRequests(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(openSwarmUpdates(t, s)); n != 0 {
		t.Fatalf("%d open after closing, want 0", n)
	}
	if req, err := s.RequestByID(ctx, id); err != nil || req.State != "withdrawn" {
		t.Fatalf("request = %+v, %v; want it withdrawn", req, err)
	}
}
