package runtime

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/db"
	"github.com/AlexanderTar/swarmrun/internal/items"
)

// BUG-209: an integrated checkpoint written while a child task is still open can never open the finish
// request (a child finishing later moves it past the checkpoint), so it is refused and names the child.
// Once the child is done, a new integrated opens exactly one request.
func TestIntegratedRefusedWhileChildOpen(t *testing.T) {
	t.Parallel()
	s, _, _ := newStore(t)
	ctx := context.Background()
	key, orch, _, err := s.StartSpike(ctx, SpikeInput{Name: "Bump deps", Intent: "chore", Kind: Fake, Model: "fake-1"})
	if err != nil {
		t.Fatal(err)
	}
	ses := mustSessionID(t, s, orch.ID)
	if _, err := s.WriteCheckpoint(ctx, ses, CheckpointInput{Kind: Accepted, Summary: "bumping"}); err != nil {
		t.Fatal(err)
	}
	var open items.Item
	for i, status := range []string{"done", "ready"} {
		child, err := s.Items.Create(ctx, items.CreateInput{Type: items.Task, ParentKey: key, Title: "Part " + string(rune('A'+i))}, items.User("board"))
		if err != nil {
			t.Fatal(err)
		}
		mustExec(t, s.DB, `UPDATE items SET status = ?, updated_at = ? WHERE id = ?`, status, db.Millis(s.Now()), child.ID)
		if status == "ready" {
			open = child
		}
	}
	integrated := CheckpointInput{Kind: Integrated, Summary: "merged",
		Git:          []GitRef{{Repo: "proj", Branch: "swarm/chore-1", SHA: "3f9c2ab0000"}},
		Verification: []Verify{{Cmd: "go test ./...", Phase: "green", OK: true}}}
	_, err = s.WriteCheckpoint(ctx, ses, integrated)
	if err == nil || !strings.Contains(err.Error(), open.Key) {
		t.Fatalf("integrated with a ready child: err = %v, want a refusal naming %s", err, open.Key)
	}
	if n := openAccepts(t, s, key); n != 0 {
		t.Fatalf("a refused integrated opened %d finish requests, want 0", n)
	}

	mustExec(t, s.DB, `UPDATE items SET status = 'done', updated_at = ? WHERE id = ?`, db.Millis(s.Now()), open.ID)
	if _, err := s.WriteCheckpoint(ctx, ses, integrated); err != nil {
		t.Fatalf("integrated once every child is done: %v", err)
	}
	if n := openAccepts(t, s, key); n != 1 {
		t.Fatalf("open accept_fix = %d, want 1", n)
	}
}

func openAccepts(t *testing.T, s *Store, key string) int {
	t.Helper()
	var n int
	if err := s.DB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM requests
		WHERE item_id = ? AND kind IN ('accept_epic', 'accept_fix') AND state = 'open'`, mustItemID(t, s, key)).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// finishEpicChildren marks the fixture epic's stories done: an orchestrator integrates only finished work.
func finishEpicChildren(t *testing.T, s *Store) {
	t.Helper()
	mustExec(t, s.DB, `UPDATE items SET status = 'done' WHERE parent_id = (SELECT id FROM items WHERE key = 'EPIC-1')`)
}

// A draft follow-up under a Done root is exempt only while the integrated changes nothing. An integrated with
// new shas reopens the root, and then the draft is an open child that would keep the finish request closed.
func TestIntegratedNewWorkOnDoneRootRefusedWithDraftFollowUp(t *testing.T) {
	t.Parallel()
	s, ses, key := doneRootWithFollowUpTask(t)
	draft, err := s.Items.Create(context.Background(), items.CreateInput{Type: items.Task, ParentKey: key, Title: "Later"}, items.User("board"))
	if err != nil {
		t.Fatal(err)
	}
	if draft.Status != items.Draft {
		t.Fatalf("setup: follow-up status = %s, want draft", draft.Status)
	}
	_, err = writeIntegrated(s, ses, followUpGit)
	var ie *items.Error
	if !errors.As(err, &ie) || ie.Code != items.CodeBadRequest || !strings.Contains(ie.Message, draft.Key) {
		t.Fatalf("integrated with new shas and a draft follow-up: err = %v, want a bad-request refusal naming %s", err, draft.Key)
	}
	if st := itemStatus(t, s, key); st != items.Done {
		t.Fatalf("a refused integrated moved the root to %s, want done", st)
	}

	// The same shas change nothing, so the draft stays exempt.
	same := []GitRef{{Repo: "proj", Branch: "swarm/chore-1", SHA: "3f9c2ab0000"}, {Repo: "docs", Branch: "swarm/chore-1", SHA: "aaa1110000"}}
	if _, err := writeIntegrated(s, ses, same); err != nil {
		t.Fatalf("integrated with the shas the root finished with: %v", err)
	}
}
