package runtime

import (
	"context"
	"errors"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/attribution"
	"github.com/AlexanderTar/swarmrun/internal/items"
)

// A hosted assistant must quote the user's own words when it approves or
// confirms repositories for them. The rule holds in the store, so it covers
// every way in (typed tool, swarm_api), not only the typed tool.
func TestAssistantApprovalNeedsTheUsersWords(t *testing.T) {
	t.Parallel()
	asAssistant := func(ctx context.Context) context.Context {
		return attribution.With(ctx, attribution.Who{GrantID: "grant_1", ClientName: "Claude"})
	}
	assertBadRequest := func(t *testing.T, err error) {
		t.Helper()
		var ie *items.Error
		if !errors.As(err, &ie) || ie.Code != items.CodeBadRequest {
			t.Fatalf("want a bad-request refusal, got %v", err)
		}
	}

	t.Run("approve", func(t *testing.T) {
		t.Parallel()
		s, _, _ := newStore(t)
		ctx := context.Background()
		req, _, art := seedSectionApproval(t, s)
		in := ApproveInput{SectionSHA256: art.Sections[0].SHA256, Via: "assistant", Comment: "  \n"}
		_, err := s.Approve(asAssistant(ctx), req.ID, in)
		assertBadRequest(t, err)
		if got := notifiedCount(s, "request.assistant_approved"); got != 0 {
			t.Fatalf("a refused approval raised %d notifications", got)
		}
		if out, _ := s.RequestByID(ctx, req.ID); out.State != "open" {
			t.Fatalf("a refused approval resolved the request: %s", out.State)
		}
		in.Comment = "yes, ship it"
		if out, err := s.Approve(asAssistant(ctx), req.ID, in); err != nil || out.State != "approved" {
			t.Fatalf("approve with the user's words = %+v, %v", out, err)
		}
	})

	t.Run("a board approve needs no comment", func(t *testing.T) {
		t.Parallel()
		s, _, _ := newStore(t)
		req, _, art := seedSectionApproval(t, s)
		out, err := s.Approve(context.Background(), req.ID, ApproveInput{SectionSHA256: art.Sections[0].SHA256, Via: "board"})
		if err != nil || out.State != "approved" {
			t.Fatalf("board approve = %+v, %v", out, err)
		}
		if got := notifiedCount(s, "request.assistant_approved"); got != 0 {
			t.Fatalf("a board approval raised %d assistant notifications", got)
		}
	})

	t.Run("confirm repos", func(t *testing.T) {
		t.Parallel()
		s, _, _ := newStore(t)
		ctx := context.Background()
		repo := seedRepo(t, s, "chat")
		_, a, _, _ := s.StartSpike(ctx, SpikeInput{Name: "Confirm", Intent: "feature", Kind: Fake, Model: "fake-1", Repos: []string{repo}})
		ses, _ := s.LatestSession(ctx, a.ID)
		req, err := s.askConfirmRepos(ctx, ses.ID, AskInput{Kind: "confirm_repos", Prompt: "confirm",
			Repos: []ReposProposal{{Repo: repo, Reason: "selected"}}})
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.ConfirmRepos(asAssistant(ctx), req.ID, []string{repo}, " ", 1, "assistant", "")
		assertBadRequest(t, err)
		if got := notifiedCount(s, "request.assistant_approved"); got != 0 {
			t.Fatalf("a refused confirmation raised %d notifications", got)
		}
		if out, _ := s.RequestByID(ctx, req.ID); out.State != "open" {
			t.Fatalf("a refused confirmation resolved the request: %s", out.State)
		}
		// Board and CLI callers confirm without a comment.
		if out, err := s.ConfirmRepos(ctx, req.ID, []string{repo}, "", 1, "board", ""); err != nil || out.State != "approved" {
			t.Fatalf("board confirm = %+v, %v", out, err)
		}
	})
}
