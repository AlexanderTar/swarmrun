package runtime

import (
	"context"
	"testing"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/mcpshare"
)

// offerFrom opens an mcp_share offer for a server a's session added, the way
// the turn-end detection does.
func offerFrom(t *testing.T, s *Store, a Agent, name string) {
	t.Helper()
	sv := mcpshare.Server{Name: name, Transport: "stdio", Command: "c", Enabled: true}
	if err := s.offerMCPServer(context.Background(), a, sv); err != nil {
		t.Fatal(err)
	}
	if got := openShareRequests(t, s); len(got) != 1 {
		t.Fatalf("open offers = %+v, want one", got)
	}
}

func TestAnOpenOfferDoesNotStopAResumedAgentHearingItsOpenQuestion(t *testing.T) {
	t.Parallel()
	s, _, _ := newStore(t)
	ctx := context.Background()
	_, a, _, err := s.StartSpike(ctx, SpikeInput{Name: "Offer", Intent: "feature", Kind: Fake, Model: "fake-1"})
	if err != nil {
		t.Fatal(err)
	}
	ses := mustSessionID(t, s, a.ID)
	q, err := s.AskQuestion(ctx, ses, "Which sync strategy?", []string{"Pull", "Push"})
	if err != nil {
		t.Fatal(err)
	}
	offerFrom(t, s, a, "added-srv")

	s.DB.ExecContext(ctx, `UPDATE sessions SET state = 'paused', provider_session_id = NULL WHERE id = ?`, ses)
	if _, err := s.Resume(ctx, a.Name, "", ""); err != nil {
		t.Fatal(err)
	}
	p, n := relayFor(t, s, a.ID, q.ID)
	if n != 1 || p["next"] != reaskQuestionNext {
		t.Fatalf("question relay = %d × %v, want the question re-asked once on the fresh session", n, p)
	}
}

func TestAnOpenOfferDoesNotStopAQuotaWakeResurfacingItsOpenQuestion(t *testing.T) {
	t.Parallel()
	s, tm, fa := newStore(t)
	ctx := context.Background()
	_, a, _, err := s.StartSpike(ctx, SpikeInput{Name: "Offer", Intent: "feature", Kind: Fake, Model: "fake-1"})
	if err != nil {
		t.Fatal(err)
	}
	ses := mustSessionID(t, s, a.ID)
	q, err := s.AskQuestion(ctx, ses, "Which sync strategy?", []string{"Pull", "Push"})
	if err != nil {
		t.Fatal(err)
	}
	offerFrom(t, s, a, "added-srv")
	// The question belongs to a session this one cannot see (a predecessor's).
	_, other, _, err := s.StartSpike(ctx, SpikeInput{Name: "Predecessor", Intent: "feature", Kind: Fake, Model: "fake-1"})
	if err != nil {
		t.Fatal(err)
	}
	prev := mustSessionID(t, s, other.ID)
	mustExec(t, s.DB, `UPDATE sessions SET state = 'completed' WHERE id = ?`, prev) // not woken itself
	mustExec(t, s.DB, `UPDATE requests SET session_id = ? WHERE id = ?`, prev, q.ID)

	tm.clk.Advance(time.Minute) // the question's own relay predates this cutoff cycle
	panes(tm, Pane{Session: a.Name, Command: "swarm-fake-agent"})
	tm.captures[a.Name] = []string{"─────\n❯ \n─────\n"}
	if _, err := s.WakeOnQuotaReset(ctx, Fake, tm.clk.Now()); err != nil {
		t.Fatal(err)
	}
	if want := QuotaResetNotice() + " " + OpenRequestsReminder(1); fa.LastWakeTarget.Notice != want {
		t.Fatalf("notice = %q, want %q (the offer is not the agent's to ask)", fa.LastWakeTarget.Notice, want)
	}
	if p, n := relayFor(t, s, a.ID, q.ID); n != 1 || p["next"] != reaskQuestionNext {
		t.Fatalf("question relay = %d × %v, want it re-relayed once", n, p)
	}
}

func TestAnOpenOfferAloneDoesNotKeepAnAgentAwakeForTheQuotaWake(t *testing.T) {
	t.Parallel()
	s, tm, _ := newStore(t)
	ctx := context.Background()
	seedEpicWithTwoTasks(t, s)
	idle := spawnRunning(t, s, tm, "TASK-1", "")
	ses, err := s.LatestSession(ctx, idle.ID)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, s.DB, `INSERT INTO checkpoints (id, session_id, agent_id, item_id, kind, attempt, summary, daemon_written, created_at)
		VALUES ('ckp_done', ?, ?, ?, 'completed', 1, 'done', 1, 1)`, ses.ID, idle.ID, idle.ItemID)
	mustExec(t, s.DB, `UPDATE messages SET state = 'acked' WHERE to_agent_id = ?`, idle.ID)
	offerFrom(t, s, idle, "added-srv")

	if pending, err := s.quotaWakePending(ctx, idle.ID, ses.ID); err != nil || pending {
		t.Fatalf("quotaWakePending = %v, %v; an offer alone is not something the agent should be woken for", pending, err)
	}
}

func TestAnOpenOfferAloneDoesNotProtectAnAgentFromACapacityHandoff(t *testing.T) {
	t.Parallel()
	s, tm, _ := newStore(t)
	ctx := context.Background()
	setLimits(t, s, 8)
	seedEpicWithTwoTasks(t, s)
	spawnRunning(t, s, tm, "TASK-1", "")
	newest := spawnRunning(t, s, tm, "TASK-2", "") // the newest slot-holder is paused first
	offerFrom(t, s, newest, "added-srv")
	setLimits(t, s, 1)

	if err := s.EnforceCapacity(ctx); err != nil {
		t.Fatal(err)
	}
	if ops := capacityOps(t, s); ops[newest.ID] != "queued" {
		t.Fatalf("capacity ops = %v, want the newest agent, holding only an offer, handed off", ops)
	}
}
