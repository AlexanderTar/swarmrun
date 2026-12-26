package items_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/events"
	"github.com/AlexanderTar/swarmrun/internal/items"
)

const foldedInto = "Folded into CHORE-1"

func closeOutside(t *testing.T, s *items.Store, key string, to items.Status, by items.Actor, edit func(*items.Patch)) error {
	t.Helper()
	p := items.Patch{Status: &to, CloseReason: foldedInto, Revision: mustGet(t, s, key).Revision}
	if edit != nil {
		edit(&p)
	}
	_, err := s.Update(ctx, key, p, by)
	return err
}

// Any top-level orchestrator may close any open root it doesn't own, with a reason the item keeps.
func TestCloseOutsideRoots(t *testing.T) {
	for _, to := range []items.Status{items.Cancelled, items.Done} {
		for _, typ := range []items.Type{items.Epic, items.Bug, items.Chore, items.Spike} {
			for _, from := range []items.Status{items.Draft, items.Ready, items.InProgress, items.InReview, items.Blocked} {
				t.Run(string(typ)+" "+string(from)+" to "+string(to), func(t *testing.T) {
					s := newStore(t)
					orch := items.Orchestrator("agt_o", mk(t, s, items.Chore, "", "Mine").ID)
					root := mk(t, s, typ, "", "Theirs")
					childType := items.Task
					if typ == items.Epic {
						childType = items.Story
					}
					child := mk(t, s, childType, root.Key, "Child")
					if from != items.Draft {
						setStatus(t, s, root, from)
					}
					req := seedRequest(t, s.DB, root, "accept_fix", "open")
					if err := closeOutside(t, s, root.Key, to, orch, nil); err != nil {
						t.Fatal(err)
					}
					got := mustGet(t, s, root.Key)
					if got.Status != to || got.Override == nil || got.Override.Reason != foldedInto || got.Override.Agent != "agt_o" {
						t.Fatalf("closed item = %s %+v", got.Status, got.Override)
					}
					wantStatus(t, s, child.Key, items.Cancelled)
					var state string
					if err := s.DB.QueryRow(`SELECT state FROM requests WHERE id = ?`, req).Scan(&state); err != nil || state != "stale" {
						t.Fatalf("request state = %q, %v", state, err)
					}
				})
			}
		}
	}
}

func TestCloseOutsideStoryAndTask(t *testing.T) {
	for _, to := range []items.Status{items.Cancelled, items.Done} {
		s, _, story, orch := crossRootFixture(t, items.InProgress)
		one, two := mk(t, s, items.Task, story.Key, "One"), mk(t, s, items.Task, story.Key, "Two")
		if err := closeOutside(t, s, one.Key, to, orch, nil); err != nil {
			t.Fatalf("task to %s: %v", to, err)
		}
		wantStatus(t, s, one.Key, to)
		wantStatus(t, s, two.Key, two.Status)
		if err := closeOutside(t, s, story.Key, to, orch, nil); err != nil {
			t.Fatalf("story to %s: %v", to, err)
		}
		wantStatus(t, s, story.Key, to)
		wantStatus(t, s, two.Key, items.Cancelled)
	}
}

// The item's audit event names who closed it, from which root, and why.
func TestCloseOutsideIsAudited(t *testing.T) {
	s, foreign, _, orch := crossRootFixture(t, items.Ready)
	if err := closeOutside(t, s, foreign.Key, items.Cancelled, orch, nil); err != nil {
		t.Fatal(err)
	}
	evs, err := s.Events.ForItem(ctx, foreign.Key, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range evs {
		if ev.Type == events.ItemResolved {
			for _, want := range []string{`"actor":"agt_o"`, `"actor_root":"CHORE-1"`, `"status":"cancelled"`, foldedInto} {
				if !strings.Contains(string(ev.Payload), want) {
					t.Errorf("payload = %s, want %s", ev.Payload, want)
				}
			}
			return
		}
	}
	t.Fatal("no item.resolved event")
}

// Reopening an item closed from outside drops the close's reason.
func TestReopenAfterCloseOutside(t *testing.T) {
	s, foreign, _, orch := crossRootFixture(t, items.Ready)
	if err := closeOutside(t, s, foreign.Key, items.Cancelled, orch, nil); err != nil {
		t.Fatal(err)
	}
	if err := move(t, s, foreign.Key, items.Ready, user); err != nil {
		t.Fatal(err)
	}
	if got := mustGet(t, s, foreign.Key); got.Status != items.Ready || got.Override != nil {
		t.Fatalf("reopened = %s %+v", got.Status, got.Override)
	}
}

// The closed root's own orchestrator may still integrate before it is stopped; that must not undo the close.
func TestCloseOutsideAsDoneIsNotReopenedByNewWork(t *testing.T) {
	s, foreign, _, orch := crossRootFixture(t, items.InProgress)
	if err := closeOutside(t, s, foreign.Key, items.Done, orch, nil); err != nil {
		t.Fatal(err)
	}
	if err := reopen(s, foreign.Key); err != nil {
		t.Fatal(err)
	}
	if got := mustGet(t, s, foreign.Key); got.Status != items.Done || got.Override == nil {
		t.Fatalf("closed root = %s %+v", got.Status, got.Override)
	}
}

func TestCloseOutsideRefused(t *testing.T) {
	s, foreign, _, orch := crossRootFixture(t, items.Ready)
	mine := mustGet(t, s, "CHORE-1")
	child := orch
	child.Child = true
	worker := items.Actor{Kind: items.ActorAgent, AgentID: "agt_w", Role: "coder", RootID: mine.ID}
	done, cancelled := mk(t, s, items.Bug, "", "Done"), mk(t, s, items.Bug, "", "Cancelled")
	setStatus(t, s, done, items.Done)
	setStatus(t, s, cancelled, items.Cancelled)
	for _, c := range []struct {
		name string
		key  string
		to   items.Status
		by   items.Actor
		edit func(*items.Patch)
		want string
	}{
		{"no reason", foreign.Key, items.Cancelled, orch, func(p *items.Patch) { p.CloseReason = "" }, "close_reason"},
		{"blank reason", foreign.Key, items.Cancelled, orch, func(p *items.Patch) { p.CloseReason = "  " }, "1–300"},
		{"long reason", foreign.Key, items.Cancelled, orch, func(p *items.Patch) { p.CloseReason = strings.Repeat("x", 301) }, "1–300"},
		{"not a close", foreign.Key, items.InProgress, orch, nil, "done or cancelled"},
		{"with other changes", foreign.Key, items.Cancelled, orch, func(p *items.Patch) { p.Title = ptr("x") }, "combined"},
		{"own root", mine.Key, items.Done, orch, nil, "own"},
		{"child orchestrator", foreign.Key, items.Cancelled, child, nil, "top-level orchestrator"},
		{"worker", foreign.Key, items.Cancelled, worker, nil, "top-level orchestrator"},
		{"user", foreign.Key, items.Cancelled, user, nil, "top-level orchestrator"},
		{"already done", done.Key, items.Cancelled, orch, nil, "Done"},
		{"already cancelled", cancelled.Key, items.Done, orch, nil, "Cancelled"},
		{"stale revision", foreign.Key, items.Cancelled, orch, func(p *items.Patch) { p.Revision++ }, items.StaleRevision},
	} {
		before := mustGet(t, s, c.key)
		err := closeOutside(t, s, c.key, c.to, c.by, c.edit)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want it to contain %q", c.name, err, c.want)
		}
		if got := mustGet(t, s, c.key); got.Status != before.Status || got.Revision != before.Revision {
			t.Errorf("%s: a refused close changed the item: %s", c.name, got.Status)
		}
	}
}

// Agents still at work on the item's root hold the close back until the caller says to stop them.
func TestCloseOutsideNeedsStopAgentsWhileAgentsWork(t *testing.T) {
	s, foreign, _, orch := crossRootFixture(t, items.InProgress)
	agent, _ := seedSessionRole(t, s.DB, foreign, "orchestrator", "running")
	err := closeOutside(t, s, foreign.Key, items.Cancelled, orch, nil)
	if err == nil || !strings.Contains(err.Error(), agent) || !strings.Contains(err.Error(), "stop_agents") {
		t.Fatalf("err = %v", err)
	}
	wantStatus(t, s, foreign.Key, items.InProgress)
	if err := closeOutside(t, s, foreign.Key, items.Cancelled, orch, func(p *items.Patch) { p.StopAgents = true }); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, s, foreign.Key, items.Cancelled)
}

// Integrated code that never reached the default branch is dropped only on purpose.
func TestCloseOutsideLandedCheck(t *testing.T) {
	for _, to := range []items.Status{items.Cancelled, items.Done} {
		s, foreign, _, orch := crossRootFixture(t, items.InReview)
		seedCheckpoint(t, s.DB, foreign, "integrated", 1, later(s), `[{"repo":"r","branch":"b","sha":"112d3dfc"}]`)
		exec(t, s.DB, `UPDATE agents SET state = 'finished'`)
		s.CheckLanded = func(context.Context, *sql.Tx, items.Item, []byte) error { return errors.New("112d3df is not on main") }
		if err := closeOutside(t, s, foreign.Key, to, orch, nil); err == nil || !strings.Contains(err.Error(), "112d3df") {
			t.Fatalf("to %s: err = %v", to, err)
		}
		if err := closeOutside(t, s, foreign.Key, to, orch, func(p *items.Patch) { p.AbandonUnmerged = true }); err != nil {
			t.Fatal(err)
		}
		wantStatus(t, s, foreign.Key, to)
	}
}
